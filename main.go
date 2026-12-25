// Command doener archives a stack of discs, unattended.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"git.home/seb/doener/internal/config"
	"git.home/seb/doener/internal/drive"
	"git.home/seb/doener/internal/engine"
	"git.home/seb/doener/internal/identify"
	"git.home/seb/doener/internal/job"
	"git.home/seb/doener/internal/library"
	"git.home/seb/doener/internal/llm"
	"git.home/seb/doener/internal/termimg"
)

const usage = `doener archives DVDs, Blu-rays and audio CDs, unattended.

Usage: doener [-config file] <command>

  run [-once] [-force]   rip disc after disc; -once stops after the current one,
                         -force also rips discs that were archived before
  process                work off the queue without touching the drives
  status [-all]          list jobs; finished ones only with -all
  questions              show the open questions
  answer [job [answer]]  answer questions, interactively if no answer is given
  show <job>             show everything about a job
  publish [job]          move finished jobs to the library, if auto_publish is off
  retry <job>            identify or file a job again
  extras <movie's job>   get the making-ofs etc. that were left out
  undo <job>           take a job back out of the library and ask what it is
  clean <job>            delete what is left of a job in the staging area
  doctor                 check the setup
  config [init]          print the configuration file's path, or create it

Jobs can be abbreviated to any unique part of their ID.
`

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "doener:", err)
		os.Exit(1)
	}
}

type app struct {
	config *config.Config
	store  *job.Store
	in     *bufio.Reader
}

func run() error {
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	path := flag.String("config", "", "")
	flag.Parse()
	explicit := *path != ""
	if !explicit {
		*path = config.DefaultPath()
	}
	cmd, args := flag.Arg(0), flag.Args()
	if len(args) > 0 {
		args = args[1:]
	}
	switch cmd {
	case "", "help":
		fmt.Print(banner(), "\n", usage)
		return nil
	case "config":
		return configCommand(*path, args)
	}

	c, err := config.Load(*path, explicit)
	if err != nil {
		return err
	}
	s, err := job.Open(c.StateDir)
	if err != nil {
		return err
	}
	a := &app{c, s, bufio.NewReader(os.Stdin)}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	switch cmd {
	case "run":
		once := fs.Bool("once", false, "stop after the current disc")
		force := fs.Bool("force", false, "rip discs that were archived before")
		if err := fs.Parse(args); err != nil {
			return err
		}
		e, err := engine.New(c, s)
		if err != nil {
			return err
		}
		e.Force = *force
		if isTerminal(os.Stdout) {
			fmt.Println(banner())
		}
		return e.Run(ctx, *once)
	case "process":
		e, err := engine.New(c, s)
		if err != nil {
			return err
		}
		return e.Process(ctx)
	case "status":
		all := fs.Bool("all", false, "include finished jobs")
		if err := fs.Parse(args); err != nil {
			return err
		}
		return a.status(*all)
	case "questions":
		return a.questions()
	case "answer":
		return a.answer(args)
	case "publish":
		return a.publish(args)
	case "doctor":
		return a.doctor(ctx)
	case "show", "retry", "extras", "undo", "clean":
		if len(args) != 1 {
			return fmt.Errorf("usage: doener %s <job>", cmd)
		}
		j, err := s.Find(args[0])
		if err != nil {
			return err
		}
		switch cmd {
		case "show":
			a.show(j)
			return nil
		case "retry":
			return a.retry(j)
		case "extras":
			return a.extras(j)
		case "undo":
			if j, err = engine.Undo(s, c.Library, j.ID); err != nil {
				return err
			}
			fmt.Printf("%s is back in %s. Now tell me what it is: doener answer %s\n", j.Label, j.Dir, j.ID)
			return nil
		default:
			return a.clean(j)
		}
	}
	return fmt.Errorf("unknown command %q, see doener help", cmd)
}

func configCommand(path string, args []string) error {
	if len(args) == 0 {
		fmt.Println(path)
		return nil
	}
	if args[0] != "init" {
		return errors.New("usage: doener config [init]")
	}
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
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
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
		note := j.Progress
		switch {
		case j.Error != "":
			note = j.Error
		case j.Question != nil:
			note, _, _ = strings.Cut(j.Question.Text, "\n")
		case len(j.Warnings) > 0:
			note = "warning: " + j.Warnings[0]
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", j.ID, j.State, j.Name(), note)
	}
	w.Flush()
	listed := map[string]bool{}
	for _, j := range jobs {
		if missing := identify.Missing(jobs, j.Identity); len(missing) > 0 && !listed[j.Identity.Album.ReleaseID] {
			listed[j.Identity.Album.ReleaseID] = true
			fmt.Printf("incomplete: %s - %s, missing disc %s\n", j.Identity.Album.Artist, j.Identity.Title,
				strings.Trim(strings.ReplaceAll(fmt.Sprint(missing), " ", ", "), "[]"))
		}
	}
	fmt.Printf("%d jobs, %d done, %d waiting for an answer\n", len(jobs), done, open)
	return nil
}

func duration(sec float64) string {
	return (time.Duration(sec) * time.Second).String()
}

func (a *app) files(j *job.Job) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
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
		}
		fmt.Fprintf(w, "  title %d\t%s\t%s\t%s\n", f.Title, duration(f.Seconds), role, path)
	}
	w.Flush()
}

func (a *app) show(j *job.Job) {
	fmt.Printf("%s  %s  %s\nlabel: %s  name: %s  type: %s\n", j.ID, j.State, j.Name(), j.Label, j.DiscName, j.DiscType)
	if j.Identity != nil {
		fmt.Println("known from:", j.Identity.Source)
	}
	if j.Error != "" {
		fmt.Println("error:", j.Error)
	}
	for _, w := range j.Warnings {
		fmt.Println("warning:", w)
	}
	a.files(j)
	if j.Question != nil {
		printQuestion(j.Question)
	}
	for _, l := range j.Log {
		fmt.Println(" ", l)
	}
}

func printQuestion(q *job.Question) {
	fmt.Println(q.Text)
	for i, c := range q.Choices {
		fmt.Printf("  %d) %s\n", i+1, c.Label)
	}
}

// pictures shows previews of the titles and the posters of the choices.
func (a *app) pictures(j *job.Job) {
	if !isTerminal(os.Stdout) || !termimg.Supported() {
		return
	}
	show := func(caption, path string, rows int) {
		if b, err := os.ReadFile(path); err == nil {
			fmt.Println(caption)
			if err := termimg.Show(os.Stdout, b, rows); err != nil {
				fmt.Println(err)
			}
		}
	}
	for _, f := range j.Files {
		show(fmt.Sprintf("title %d, %s", f.Title, duration(f.Seconds)), engine.TitlePreview(j, f.Title), 6)
	}
	if j.Question != nil {
		for i, c := range j.Question.Choices {
			show(fmt.Sprintf("%d) %s", i+1, c.Label), engine.ChoicePreview(j, i+1), 12)
		}
	}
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
		printQuestion(j.Question)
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
			printQuestion(j.Question)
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
				printQuestion(j.Question)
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
	_, err := a.store.Update(j.ID, func(j *job.Job) error {
		switch {
		case len(j.Files) == 0:
			return errors.New("nothing was ripped; insert the disc again")
		case j.State == job.Ripping || j.State == job.Done:
			return fmt.Errorf("job %s is %s", j.ID, j.State)
		case j.Identity != nil && (j.Question == nil || j.Question.Kind == job.AskExists):
			j.State = job.Ready
		default:
			j.State = job.Ripped
		}
		j.Question, j.Error, j.Attempts, j.RetryAt = nil, "", 0, time.Time{}
		j.Logf("retry")
		return nil
	})
	if err == nil {
		a.hint()
	}
	return err
}

// extras asks for the extras of a movie. Those that are still in the staging
// area are then filed as well, the others come with the next visit of the disc.
func (a *app) extras(j *job.Job) error {
	j, err := a.store.Update(j.ID, func(j *job.Job) error {
		switch {
		case j.Kind != job.Video || j.State == job.Failed:
			return errors.New("this is no movie")
		case j.Identity == nil:
			return fmt.Errorf("I don't know yet what it is, see: doener status")
		case j.Identity.Type != "movie":
			return errors.New("this is no movie; everything on the disc was ripped")
		case j.State == job.Done && len(j.LeftOut) == 0:
			return errors.New("there are no further extras")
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

func (a *app) clean(j *job.Job) error {
	if j.State == job.Ripping || j.State == job.Ready || j.State == job.Prepared && j.Publish {
		return fmt.Errorf("job %s is %s", j.ID, j.State)
	}
	left, _ := filepath.Glob(filepath.Join(j.Dir, "*"))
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
	key, err = a.config.Fanart.Key()
	if err == nil && key == "" {
		fmt.Println("- fanart.tv key: none, so there will be no artwork")
	} else {
		check("fanart.tv key", err)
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
	if bad > 0 {
		return fmt.Errorf("%d problems", bad)
	}
	return nil
}
