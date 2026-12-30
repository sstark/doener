package cli

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
)

func (b *builder) addCheckEpisodes() {
	season, dry := 0, false
	c := b.add("jobs", &cobra.Command{Use: "check-episodes [job]...", Short: "Compare the episodes in staging with their credits",
		Long: "Compares the episodes of all jobs in staging, or only of some, with their credits\nand dialogue. A <job> may match several, e.g. all discs of a show. Changes nothing.",
		Args: cobra.ArbitraryArgs, ValidArgsFunction: completeChecks(&b.path)}, func(a *app, cmd *cobra.Command, args []string) error {
		if !cmd.Flags().Changed("season") { // 0 are the specials
			season = -1
		}
		jobs, skipped, err := a.toCheck(args, season)
		if err != nil {
			return err
		}
		if dry {
			a.printPlan(jobs, skipped)
			return nil
		}
		return a.checkEpisodes(cmd, jobs)
	})
	c.Flags().IntVarP(&season, "season", "s", 0, "only this season")
	c.Flags().BoolVarP(&dry, "dry-run", "n", false, "only list what would be checked")
	_ = c.RegisterFlagCompletionFunc("season", cobra.NoFileCompletions)
}

// skippedJob is a show in staging whose episodes can't be checked.
type skippedJob struct {
	job *job.Job
	why error
}

// inStaging tells whether a job isn't published yet.
func inStaging(j *job.Job) bool { return j.State != job.Done }

// toCheck returns the jobs in staging that match any of the words, or all if
// there are none. Season -1 means all.
func (a *app) toCheck(words []string, season int) (jobs []*job.Job, skipped []skippedJob, err error) {
	seen := map[string]bool{}
	// add returns why nothing was added.
	add := func(hits []*job.Job) (why error) {
		found := false
		for _, j := range hits {
			err := identify.Checkable(j)
			switch {
			case !inStaging(j):
				why = errors.New("already published, and only jobs in staging are checked")
				continue
			case err == nil && season >= 0 && j.Identity.Season != season:
				why = fmt.Errorf("nothing of season %d in staging", season)
				continue
			case err != nil:
				why = err
			default:
				found = true
			}
			if seen[j.ID] {
				continue
			}
			seen[j.ID] = true
			if err == nil {
				jobs = append(jobs, j)
			} else if j.Kind == job.Video && (j.Identity == nil || j.Identity.Type == "tv") {
				skipped = append(skipped, skippedJob{j, err})
			}
		}
		if found {
			return nil
		}
		return why
	}
	if len(words) == 0 {
		all, err := a.store.List()
		if err != nil {
			return nil, nil, err
		}
		add(all)
		if len(jobs) == 0 {
			return nil, nil, errors.New("there are no episodes to check in staging")
		}
		return jobs, skipped, nil
	}
	for _, word := range words {
		hits, err := a.store.Matches(word)
		if err != nil {
			return nil, nil, err
		}
		// "The Knick, season 1" is not season 10.
		exact := func(j *job.Job) bool {
			return strings.EqualFold(j.SeasonName(), word) || strings.EqualFold(j.Name(), word)
		}
		if slices.ContainsFunc(hits, exact) {
			hits = slices.DeleteFunc(hits, func(j *job.Job) bool { return !exact(j) })
		}
		if err := add(hits); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", word, err)
		}
	}
	return jobs, skipped, nil
}

// printPlan lists what would be checked.
func (a *app) printPlan(jobs []*job.Job, skipped []skippedJob) {
	n := 0
	for _, season := range identify.Seasons(jobs) {
		for _, j := range season {
			fmt.Fprintf(a.out, "%s  %s\n", j.ID, j.Name())
			w := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
			for _, f := range identify.Episodes(j) {
				fmt.Fprintf(w, "%s\ttitle %d\t%s\n", episodeNumber(j, j.Identity.Items[f.Title].Episodes...), f.Title, f.Name)
				n++
			}
			w.Flush()
			fmt.Fprintln(a.out)
		}
	}
	for _, s := range skipped {
		fmt.Fprintf(a.out, "Left out: %s  %s: %v\n", s.job.ID, s.job.Name(), s.why)
	}
	fmt.Fprintf(a.out, "Files that would be checked: %d\n", n)
}

func episodeNumber(j *job.Job, nums ...int) string {
	s := fmt.Sprintf("S%02d", j.Identity.Season)
	if len(nums) == 0 {
		s += "E??"
	}
	for _, n := range nums {
		s += fmt.Sprintf("E%02d", n)
	}
	return s
}

// checkEpisodes only reports, also if something is wrong.
func (a *app) checkEpisodes(cmd *cobra.Command, jobs []*job.Job) error {
	x, err := identify.New(a.config, a.store)
	if err != nil {
		return err
	}
	ctx, stop := interruptible(cmd)
	defer stop()
	progress := func(string) {}
	if isTerminal(os.Stderr) {
		progress = func(s string) { fmt.Fprint(os.Stderr, "\r\033[K"+s) }
	}
	for i, season := range identify.Seasons(jobs) {
		checks, err := x.CheckEpisodes(ctx, season, progress)
		progress("")
		if err != nil {
			return fmt.Errorf("%s: %w", season[0].SeasonName(), err)
		}
		for k, j := range season {
			if i+k > 0 {
				fmt.Fprintln(a.out)
			}
			a.printChecks(j, checks[k])
		}
	}
	return nil
}

func (a *app) printChecks(j *job.Job, checks []identify.Check) {
	fmt.Fprintf(a.out, "%s  %s\n", j.ID, j.Name())
	wrong := false
	w := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	for _, c := range checks {
		why := strings.Join(c.Why, ", ")
		if c.Result == identify.Contradicted {
			wrong = true
			why = "looks like " + episodeNumber(j, c.Looks) + ": " + why
		}
		fmt.Fprintf(w, "%s\ttitle %d\t%s\t%s\n", episodeNumber(j, c.Episodes...), c.Title, c.Result, why)
	}
	w.Flush()
	if wrong {
		fmt.Fprintf(a.out, "Nothing was changed. To correct it: doener undo %s\n", j.ID)
	}
}
