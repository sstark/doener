package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/pulse"
)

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
