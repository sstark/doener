package cli

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/sys/unix"

	"github.com/sstark/doener/internal/engine"
	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/termimg"
)

func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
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
