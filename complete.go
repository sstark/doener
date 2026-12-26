package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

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
			if n := note(j); n != "" {
				text += ", " + n
			}
			out = append(out, describe(j.ID, text))
		}
	}
	return out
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
			for _, m := range answerWord.FindAllStringSubmatch(identify.Help(kind), -1) {
				out = append(out, describe(m[1], strings.TrimSpace(m[2]+"  "+m[3])))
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
			for _, c := range j.Question.Choices {
				if v := c.Decision.Versions; len(v) == 1 {
					out = append(out, describe(fmt.Sprint(v[0].Title), c.Label))
				}
			}
		case word == "tmdb" && len(args) == 2:
			out = append(out, "movie", "tv")
		}
		return out, complete
	}
}
