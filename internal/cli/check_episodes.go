package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
)

func (b *builder) addCheckEpisodes() {
	b.forJob("check-episodes", "Compare the episodes of a job with their dialogue and credits",
		func(j *job.Job) bool { return identify.Checkable(j) == nil }, (*app).checkEpisodes)
}

// checkEpisodes only reports, also if something is wrong.
func (a *app) checkEpisodes(j *job.Job) error {
	if err := identify.Checkable(j); err != nil {
		return err
	}
	x, err := identify.New(a.config, a.store)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	progress := func(string) {}
	if isTerminal(os.Stderr) {
		progress = func(s string) { fmt.Fprint(os.Stderr, "\r\033[K"+s) }
	}
	checks, err := x.CheckEpisodes(ctx, j, progress)
	progress("")
	if err != nil {
		return err
	}
	a.printChecks(j, checks)
	return nil
}

func (a *app) printChecks(j *job.Job, checks []identify.Check) {
	fmt.Fprintf(a.out, "%s  %s\n", j.ID, j.Name())
	number := func(nums ...int) string {
		s := fmt.Sprintf("S%02d", j.Identity.Season)
		if len(nums) == 0 {
			s += "E??"
		}
		for _, n := range nums {
			s += fmt.Sprintf("E%02d", n)
		}
		return s
	}
	wrong := false
	w := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	for _, c := range checks {
		why := strings.Join(c.Why, ", ")
		if c.Result == identify.Contradicted {
			wrong = true
			why = "looks like " + number(c.Looks) + ": " + why
		}
		fmt.Fprintf(w, "%s\ttitle %d\t%s\t%s\n", number(c.Episodes...), c.Title, c.Result, why)
	}
	w.Flush()
	if wrong {
		fmt.Fprintf(a.out, "Nothing was changed. To correct it: doener undo %s\n", j.ID)
	}
}
