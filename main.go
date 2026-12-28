// Command doener archives a stack of discs, unattended.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/drive"
	"github.com/sstark/doener/internal/engine"
	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/jellyfin"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/kernlog"
	"github.com/sstark/doener/internal/library"
	"github.com/sstark/doener/internal/llm"
	"github.com/sstark/doener/internal/pulse"
	"github.com/sstark/doener/internal/termimg"
)

func main() {
	if err := rootCommand().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "doener:", err)
		os.Exit(1)
	}
}

type app struct {
	config *config.Config
	store  *job.Store
	in     *bufio.Reader
	out    io.Writer // of status and show
	now    func() time.Time
}

func initConfig(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// 0600: it may hold the TMDB key.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(config.Example); err != nil {
		return err
	}
	fmt.Println("created", path)
	return f.Close()
}

func (a *app) status(all bool) error {
	jobs, err := a.store.List()
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	done, open := 0, 0
	for _, j := range jobs {
		if j.State == job.NeedsInput {
			open++
		}
		if j.State == job.Done {
			done++
			if !all {
				continue
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", j.ID, j.State, j.Name(), note(j, a.now()))
	}
	w.Flush()
	for _, j := range jobs {
		if j.Rip == nil {
			continue
		}
		if lines := pulse.Unusual(j.Rip, a.now()); len(lines) > 0 {
			fmt.Fprintf(a.out, "%s: %s\n", j.ID, strings.Join(lines, "\n  "))
		}
	}
	listed := map[string]bool{}
	for _, j := range jobs {
		if missing := identify.Missing(jobs, j.Identity); len(missing) > 0 && !listed[j.Identity.Album.ReleaseID] {
			listed[j.Identity.Album.ReleaseID] = true
			fmt.Fprintf(a.out, "incomplete: %s - %s, missing disc %s\n", j.Identity.Album.Artist, j.Identity.Title,
				strings.Trim(strings.ReplaceAll(fmt.Sprint(missing), " ", ", "), "[]"))
		}
	}
	fmt.Fprintf(a.out, "%d jobs, %d done, %d waiting for an answer\n", len(jobs), done, open)
	return nil
}

// note is the most important thing to know about a job.
func note(j *job.Job, now time.Time) string {
	switch {
	case j.Error != "":
		return j.Error + nextTry(j, now)
	case j.Question != nil:
		first, _, _ := strings.Cut(j.Question.Text, "\n")
		return first
	case j.Progress == "":
		if w := j.OpenWarnings(); len(w) > 0 {
			return "warning: " + w[0]
		}
		if j.State == job.Prepared {
			return j.Identity.Episodes()
		}
	}
	return j.Progress
}

// nextTry tells when a job with an error is tried again by itself.
func nextTry(j *job.Job, now time.Time) string {
	if j.State == job.Failed || !j.RetryAt.After(now) {
		return ""
	}
	return " (next attempt at " + j.RetryAt.Local().Format("15:04") + ")"
}

func duration(sec float64) string {
	return (time.Duration(sec) * time.Second).String()
}

func (a *app) files(j *job.Job) {
	w := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	for _, f := range j.Files {
		path := filepath.Join(j.Dir, f.Name)
		if f.Moved {
			path = f.Dest
		}
		role := ""
		if j.Identity != nil {
			item := j.Identity.Items[f.Title]
			role = item.Role
			for _, e := range item.Episodes {
				role += fmt.Sprintf(" %d", e)
			}
			if item.Why != "" {
				role += " (" + item.Why + ")"
			}
		}
		fmt.Fprintf(w, "  title %d\t%s\t%s\t%s\n", f.Title, duration(f.Seconds), role, path)
	}
	w.Flush()
}

func (a *app) show(j *job.Job) {
	fmt.Fprintf(a.out, "%s  %s  %s\nlabel: %s  name: %s  type: %s\n", j.ID, j.State, j.Name(), j.Label, j.DiscName, j.DiscType)
	if j.Identity != nil {
		fmt.Fprintln(a.out, "known from:", j.Identity.Source)
	}
	if j.Error != "" {
		fmt.Fprintln(a.out, "error:", j.Error+nextTry(j, a.now()))
	}
	if j.Progress != "" {
		fmt.Fprintln(a.out, "now:", j.Progress)
	}
	if j.Rip != nil {
		for _, l := range pulse.Summary(j.Rip, a.now()) {
			fmt.Fprintln(a.out, "  ", l)
		}
	}
	for _, w := range j.OpenWarnings() {
		fmt.Fprintln(a.out, "warning:", w)
	}
	a.files(j)
	if j.Question != nil {
		printQuestion(a.out, j.Question)
	}
	for _, l := range j.Log {
		fmt.Fprintln(a.out, " ", l)
	}
}

func printQuestion(w io.Writer, q *job.Question) {
	fmt.Fprintln(w, q.Text)
	for i, c := range q.Choices {
		fmt.Fprintf(w, "  %d) %s\n", i+1, c.Label)
	}
}

// pictures shows what helps with the question of a job: frames of the titles,
// and the posters or covers of the choices.
func (a *app) pictures(j *job.Job) {
	t, err := termimg.Detect(os.Stdout)
	if err != nil {
		return
	}
	print := func(p []termimg.Picture, rows int) {
		if err := t.Grid(os.Stdout, p, rows); err != nil {
			fmt.Println(err)
		}
	}
	print(titlePictures(j), 6)
	rows := 10
	if j.Question != nil && len(j.Question.Choices) > 12 {
		rows = 7
	}
	print(choicePictures(j), rows)
}

// titlePictures returns frames of the titles that the question is about.
func titlePictures(j *job.Job) (out []termimg.Picture) {
	files := slices.Clone(j.Files)
	numbers := map[int]int{} // of the choices, by title
	switch identify.QuestionKind(j) {
	case job.AskLanguages, job.AskExists:
		return nil // it is clear what it is
	case job.AskVersions:
		for i, c := range j.Question.Choices {
			if v := c.Decision.Versions; len(v) == 1 {
				numbers[v[0].Title] = i + 1
			}
		}
		files = slices.DeleteFunc(files, func(f job.File) bool { return numbers[f.Title] == 0 })
	case job.AskWork, job.AskSeason:
		// A few are enough to recognize it.
		slices.SortStableFunc(files, func(a, b job.File) int { return cmp.Compare(b.Seconds, a.Seconds) })
		files = files[:min(len(files), 3)]
	}
	for _, f := range files {
		if b, err := os.ReadFile(engine.TitlePreview(j, f.Title)); err == nil {
			caption := fmt.Sprintf("title %d, %s", f.Title, duration(f.Seconds))
			if n := numbers[f.Title]; n > 0 {
				caption = fmt.Sprintf("%d) %s", n, caption)
			}
			out = append(out, termimg.Picture{Data: b, Caption: caption})
		}
	}
	return out
}

// choicePictures returns the posters or covers of the choices. Choices with the
// same picture, such as editions of an album, share it.
func choicePictures(j *job.Job) (out []termimg.Picture) {
	if j.Question == nil {
		return nil
	}
	for i, c := range j.Question.Choices {
		if c.Image == "" && c.AltImage == "" {
			continue // a file would be from an earlier question
		}
		b, err := os.ReadFile(engine.ChoicePreview(j, i+1))
		if err != nil {
			continue
		}
		caption := fmt.Sprintf("%d)", i+1)
		if k := slices.IndexFunc(out, func(p termimg.Picture) bool { return bytes.Equal(p.Data, b) }); k >= 0 {
			out[k].Caption += " " + caption
			continue
		}
		out = append(out, termimg.Picture{Data: b, Caption: caption})
	}
	return out
}

func (a *app) open() ([]*job.Job, error) {
	jobs, err := a.store.List()
	var out []*job.Job
	for _, j := range jobs {
		if j.State == job.NeedsInput && j.Question != nil {
			out = append(out, j)
		}
	}
	return out, err
}

func (a *app) questions() error {
	jobs, err := a.open()
	if err != nil {
		return err
	}
	for _, j := range jobs {
		fmt.Printf("── %s  %s\n", j.ID, j.Name())
		a.files(j)
		a.pictures(j)
		printQuestion(os.Stdout, j.Question)
		fmt.Println()
	}
	fmt.Printf("%d open questions\n", len(jobs))
	return nil
}

func (a *app) answer(args []string) error {
	var jobs []*job.Job
	if len(args) > 0 {
		j, err := a.store.Find(args[0])
		if err != nil {
			return err
		}
		if len(args) > 1 {
			if _, err := identify.Answer(a.store, a.config.Languages, j.ID, strings.Join(args[1:], " ")); err != nil {
				return err
			}
			a.hint()
			return nil
		}
		if j.State == job.Ready {
			if j, err = a.store.Update(j.ID, func(j *job.Job) error {
				if err := identify.Reopen(j, a.config.Languages); err != nil {
					return err
				}
				j.Logf("asked again")
				return nil
			}); err != nil {
				return err
			}
			fmt.Println("Your earlier answer is withdrawn. The job waits until you answer again.")
		}
		jobs = append(jobs, j)
	} else {
		var err error
		if jobs, err = a.open(); err != nil {
			return err
		}
	}
	if len(jobs) == 0 {
		fmt.Println("No open questions.")
		return nil
	}
	answered := false
	for _, j := range jobs {
		if j.State != job.NeedsInput && j.State != job.Parked {
			return fmt.Errorf("job %s has no open question (it is %s)", j.ID, j.State)
		}
		fmt.Printf("\n── %s  %s  (label %s)\n", j.ID, j.Name(), j.Label)
		a.files(j)
		a.pictures(j)
		if j.Question != nil {
			printQuestion(os.Stdout, j.Question)
		}
		for {
			fmt.Print("answer (? = help, empty = later): ")
			line, err := a.in.ReadString('\n')
			if line = strings.TrimSpace(line); line == "" {
				if errors.Is(err, io.EOF) {
					fmt.Println()
					return nil
				}
				break
			}
			if line == "?" {
				fmt.Print("  1, 2, ...                 one of the choices\n", identify.Help(identify.QuestionKind(j)))
				continue
			}
			next, err := identify.Answer(a.store, a.config.Languages, j.ID, line)
			if err != nil {
				fmt.Println(err)
				continue
			}
			answered = true
			if next.State == job.NeedsInput { // one more thing
				j = next
				a.pictures(j)
				printQuestion(os.Stdout, j.Question)
				continue
			}
			break
		}
	}
	if answered {
		a.hint()
	}
	return nil
}

// hint tells how the answer takes effect.
func (a *app) hint() {
	release, err := a.store.LockWorker()
	if err == nil {
		release()
		fmt.Println("Saved. doener isn't running, continue with: doener process")
		return
	}
	fmt.Println("Saved.")
}

// publish releases one or all prepared jobs.
func (a *app) publish(args []string) error {
	jobs, err := a.store.List()
	if err != nil {
		return err
	}
	if len(args) > 0 {
		j, err := a.store.Find(args[0])
		if err != nil {
			return err
		}
		if j.State != job.Prepared {
			return fmt.Errorf("job %s is %s, not prepared", j.ID, j.State)
		}
		jobs = []*job.Job{j}
	}
	n := 0
	for _, j := range jobs {
		if j.State != job.Prepared {
			continue
		}
		if _, err := a.store.Update(j.ID, func(j *job.Job) error { j.Publish = true; return nil }); err != nil {
			return err
		}
		fmt.Println(j.ID, j.Name())
		n++
	}
	if n == 0 {
		fmt.Println("Nothing is waiting to be published.")
		return nil
	}
	a.hint()
	return nil
}

func (a *app) retry(j *job.Job) error {
	j, err := a.store.Update(j.ID, func(j *job.Job) error {
		if err := checkRetry(j); err != nil {
			return err
		}
		if len(j.Missing()) > 0 {
			j.Refetch = true
			if j.State == job.Done || j.State == job.Prepared {
				j.Logf("the missing titles are wanted")
				return nil // the rest is fine
			}
		}
		switch {
		case j.Identity != nil && (j.Question == nil || j.Question.Kind == job.AskExists):
			j.State = job.Ready
		default:
			j.State = job.Ripped
		}
		j.Question, j.Error, j.Attempts, j.RetryAt = nil, "", 0, time.Time{}
		j.Logf("retry")
		return nil
	})
	if err != nil {
		return err
	}
	if n := len(j.Missing()); n > 0 {
		fmt.Printf("Insert %s again to get what is missing (%d titles). Only that will be ripped.\n", cmp.Or(j.DiscName, j.Label), n)
	}
	if j.State != job.Done && j.State != job.Prepared {
		a.hint()
	}
	return nil
}

// extras asks for the extras of a movie or show. Those that are still in the
// staging area are then filed as well, the others come with the next visit of the disc.
func (a *app) extras(j *job.Job) error {
	j, err := a.store.Update(j.ID, func(j *job.Job) error {
		if err := checkExtras(j); err != nil {
			return err
		}
		if j.State == job.Prepared && !j.Extras {
			// They were skipped and have to be encoded first, but not while
			// the job is being published.
			if (j.Publish || a.config.Library.AutoPublish) && !time.Now().Before(j.RetryAt) {
				return errors.New("it is just being published; try again when it is done")
			}
			j.State, j.Error, j.Attempts, j.RetryAt = job.Ready, "", 0, time.Time{}
		}
		j.Extras = true
		j.Logf("the extras are wanted")
		return nil
	})
	if err != nil {
		return err
	}
	if j.State != job.Done {
		fmt.Println("The extras that are already here will be kept.")
	}
	if n := len(j.LeftOut); n > 0 {
		fmt.Printf("Insert %s again to get %d extras.\n", j.Name(), n)
	}
	return nil
}

func (a *app) undo(j *job.Job) error {
	j, err := engine.Undo(a.store, a.config.Library, j.ID)
	if err != nil {
		return err
	}
	fmt.Printf("%s is back in %s. Now tell me what it is: doener answer %s\n", j.Label, j.Dir, j.ID)
	return nil
}

func leftovers(j *job.Job) []string {
	left, _ := filepath.Glob(filepath.Join(j.Dir, "*"))
	return left
}

func (a *app) clean(j *job.Job) error {
	if err := checkClean(j); err != nil {
		return err
	}
	left := leftovers(j)
	for _, p := range left {
		fmt.Println(" ", p)
	}
	question := fmt.Sprintf("Delete these %d files", len(left))
	if j.State != job.Done {
		question += " and forget the job (it was never filed)"
	} else if len(left) == 0 {
		fmt.Println("Nothing left.")
		return nil
	}
	fmt.Print(question + "? [y/N] ")
	line, _ := a.in.ReadString('\n')
	if strings.ToLower(strings.TrimSpace(line)) != "y" {
		return nil
	}
	if err := os.RemoveAll(j.Dir); err != nil {
		return err
	}
	if j.State != job.Done {
		return a.store.Delete(j.ID)
	}
	return nil
}

func (a *app) doctor(ctx context.Context) error {
	bad := 0
	check := func(what string, err error) {
		if err != nil {
			bad++
			fmt.Printf("✗ %s: %v\n", what, err)
			return
		}
		fmt.Println("✓", what)
	}
	for _, t := range engine.Tools(a.config) {
		_, err := exec.LookPath(t)
		check(t, err)
	}
	drives := a.config.Drives
	if len(drives) == 0 {
		drives = drive.Detect()
	}
	if len(drives) == 0 {
		check("optical drive", errors.New("none found"))
	}
	for _, d := range drives {
		_, err := drive.Status(d)
		check("drive "+d, err)
	}
	check("staging "+a.config.StagingDir, os.MkdirAll(a.config.StagingDir, 0o755))
	check("movies "+a.config.Library.Movies, library.CheckRoot(a.config.Library.Movies))
	check("shows "+a.config.Library.Shows, library.CheckRoot(a.config.Library.Shows))
	check("music "+a.config.Library.Music, library.CheckRoot(a.config.Library.Music))
	key, err := a.config.TMDB.Key()
	if err == nil && key == "" {
		err = errors.New("missing; movies and shows have to be entered by hand")
	}
	check("TMDB key", err)
	if key, err := a.config.Fanart.Key(); a.config.Fanart.URL != "" && (err != nil || key != "") {
		check("personal fanart.tv key", err)
	}
	now := time.Now()
	if a.config.AcoustID.URL != "" {
		key, _ := a.config.AcoustID.Key()
		if err := checkAcoustIDKey(a.config, now); err != nil || key != "" {
			check("AcoustID key", err)
		}
	}
	if f := a.config.MakeMKV.KeyFile; f != "" {
		_, err := config.ReadSecret(f)
		check("MakeMKV key file", err)
	}
	if c := a.config.Encode; c.Enabled {
		help, _ := exec.Command(c.Command, "--help").Output()
		var err error
		if !strings.Contains(string(help), " "+c.Encoder+"\n") {
			err = errors.New("not available in " + c.Command)
		}
		check("encoder "+c.Encoder, err)
	}
	if a.config.AI.Enabled {
		check("AI model "+a.config.AI.Model, (&llm.Client{URL: a.config.AI.URL, Model: a.config.AI.Model}).Check(ctx))
	}
	if c := a.config.Jellyfin; c.URL != "" {
		key, err := c.Key()
		if err == nil {
			var server *jellyfin.Client
			if server, err = jellyfin.New(c.URL, key); err == nil {
				err = server.Check(ctx)
			}
		}
		check("Jellyfin "+c.URL, err)
	}
	optional := unused(a.config, now)
	if !kernlog.Available(ctx) {
		optional = append(optional, "kernel log: not readable; it tells where a disc has read errors while it is still being ripped "+
			"(journalctl -k, for members of the group systemd-journal)")
	}
	if len(optional) > 0 || isTerminal(os.Stdout) {
		fmt.Println("\nOptional:")
	}
	for _, o := range optional {
		fmt.Println("-", o)
	}
	if isTerminal(os.Stdout) {
		if t, err := termimg.Detect(os.Stdout); err != nil {
			fmt.Println("- pictures: none,", err)
		} else if err := t.Grid(os.Stdout, []termimg.Picture{{Data: logoPicture, Caption: "- pictures: they work if you see the logo here"}}, 6); err != nil {
			check("pictures", err)
		}
	}
	if bad > 0 {
		return fmt.Errorf("%d problems", bad)
	}
	return nil
}
