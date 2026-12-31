package cli

import (
	"fmt"

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/pulse"
)

func (b *builder) addShow() {
	b.forJob("show", "Show everything about a job", func(*job.Job) bool { return true },
		func(a *app, j *job.Job) error { a.show(j); return nil })
}

func (a *app) show(j *job.Job) {
	fmt.Fprintf(a.out, "%s  %s  %s\nlabel: %s  name: %s  type: %s\n", j.ID, j.State, j.Name(), j.Label, j.DiscName, j.DiscType)
	if j.Identity != nil {
		fmt.Fprintln(a.out, "known from:", j.Identity.Source)
		if al := j.Identity.Album; al != nil && al.Audiobook {
			fmt.Fprintln(a.out, "filed as: audiobook")
		}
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
