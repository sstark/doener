package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/pulse"
)

func (b *builder) addStatus() {
	var all bool
	c := b.add("jobs", &cobra.Command{Use: "status", Short: "List the jobs", Args: cobra.NoArgs},
		func(a *app, _ *cobra.Command, _ []string) error { return a.status(all) })
	c.Flags().BoolVar(&all, "all", false, "include finished jobs")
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
