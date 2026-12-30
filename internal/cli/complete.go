package cli

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/media"
)

// Completion only reads the job files: no drives, no network, no locks.

const complete = cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveKeepOrder

func completeJob(path *string, offered func(*job.Job) bool) cobra.CompletionFunc {
	return func(_ *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, complete
		}
		return jobs(*path, offered), complete
	}
}

// jobs lists jobs with a description, newest first.
func jobs(path string, offered func(*job.Job) bool) (out []cobra.Completion) {
	a, err := newApp(path)
	if err != nil {
		cobra.CompErrorln(err.Error())
		return nil
	}
	all, err := a.store.List()
	if err != nil {
		cobra.CompErrorln(err.Error())
	}
	for _, j := range slices.Backward(all) {
		if offered(j) {
			text := fmt.Sprintf("%s, %s", shorten(j.Name(), 50), j.State)
			if n := note(j, time.Now()); n != "" {
				text += ", " + n
			}
			out = append(out, describe(j.ID, text))
		}
	}
	return out
}

// completeChecks offers the jobs with episodes in staging, and seasons with several jobs.
func completeChecks(path *string) cobra.CompletionFunc {
	return func(_ *cobra.Command, args []string, _ string) (out []cobra.Completion, _ cobra.ShellCompDirective) {
		offered := func(j *job.Job) bool {
			return inStaging(j) && identify.Checkable(j) == nil && !slices.Contains(args, j.ID)
		}
		if a, err := newApp(*path); err == nil {
			all, _ := a.store.List()
			all = slices.DeleteFunc(all, func(j *job.Job) bool { return !offered(j) })
			for _, season := range identify.Seasons(all) {
				if name := season[0].SeasonName(); len(season) > 1 && !slices.Contains(args, name) {
					out = append(out, describe(name, fmt.Sprintf("%d jobs", len(season))))
				}
			}
		}
		return append(out, jobs(*path, offered)...), complete
	}
}

func describe(value, text string) cobra.Completion {
	return cobra.CompletionWithDesc(value, shorten(strings.Join(strings.Fields(text), " "), 110))
}

func shorten(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// Lines of the help that start with a word: "  search <words>   look for ..."
var answerWord = regexp.MustCompile(`(?m)^  ([a-z]+)((?: \S+)*)  +(.*)$`)

func completeAnswer(path *string) cobra.CompletionFunc {
	return func(_ *cobra.Command, args []string, _ string) (out []cobra.Completion, _ cobra.ShellCompDirective) {
		a, err := newApp(*path)
		if err != nil {
			return nil, complete
		}
		if len(args) == 0 {
			return jobs(*path, func(j *job.Job) bool {
				again := *j // only to see if it works
				return j.State == job.NeedsInput || j.State == job.Parked || identify.Reopen(&again, a.config.Languages) == nil
			}), complete
		}
		j, err := a.store.Find(args[0])
		if err != nil || j.State != job.NeedsInput && j.State != job.Parked && identify.Reopen(j, a.config.Languages) != nil {
			return nil, complete
		}
		kind := identify.QuestionKind(j)
		if len(args) == 1 {
			if j.Question != nil {
				for i, c := range j.Question.Choices {
					out = append(out, describe(fmt.Sprint(i+1), c.Label))
				}
			}
			seen := map[string]bool{}
			for _, m := range answerWord.FindAllStringSubmatch(identify.Help(kind), -1) {
				if seen[m[1]] {
					continue // another example
				}
				seen[m[1]] = true
				if m[1] == "keep" && kind == job.AskVersions {
					out = append(out, describe("keep", `keep several versions (keep 1, 3), or name one in its file name (keep 1, 2=Uncut)`))
					continue
				}
				text := m[3]
				if m[2] != "" {
					text += ": " + m[1] + m[2]
				}
				out = append(out, describe(m[1], text))
			}
			return out, complete
		}
		switch word := args[1]; {
		case word == "keep" && kind == job.AskLanguages:
			var seen []string
			for _, f := range j.Files {
				for _, t := range f.Audio {
					if t.Language != "" && !slices.Contains(seen, t.Language) && !slices.Contains(args[2:], t.Language) {
						seen = append(seen, t.Language)
						out = append(out, describe(t.Language, media.LanguageName(t.Language)))
					}
				}
			}
		case word == "keep" && kind == job.AskVersions && len(args) == 2 && j.Question != nil:
			for i, c := range j.Question.Choices {
				if len(c.Decision.Versions) == 1 {
					out = append(out, describe(fmt.Sprint(i+1), c.Label))
				}
			}
		case word == "tmdb" && len(args) == 2:
			out = append(out, "movie", "tv")
		}
		return out, complete
	}
}
