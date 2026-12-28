package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/sstark/doener/internal/engine"
	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/termimg"
)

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
