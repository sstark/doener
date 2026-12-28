package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
)

func (b *builder) addAnswer() {
	c := b.add("jobs", &cobra.Command{Use: "answer [job [answer]]", Short: "Answer questions, interactively if no answer is given",
		Long: "Answer questions, interactively if no answer is given.\n\nWhich versions and languages of a video to keep can be changed until its encoding\nstarts: doener answer <job> asks again.\n\n" +
			"A plain number selects from the list of choices. What else is possible depends on\nthe question; enter ? when asked, or use the completion of the shell.",
		Example: "  doener answer                          go through all open questions\n" +
			"  doener answer inception 2              choose number 2 of the list\n" +
			"  doener answer inception keep 1, 3      keep versions 1 and 3 of the list\n" +
			"  doener answer inception keep 1, 2=Uncut\n" +
			"                                         keep versions 1 and 2, and put \"Uncut\" into\n" +
			"                                         the file name of number 2\n" +
			"  doener answer inception keep de, en    keep the audio in German and English",
		ValidArgsFunction: completeAnswer(&b.path)},
		func(a *app, _ *cobra.Command, args []string) error { return a.answer(args) })
	c.Flags().SetInterspersed(false) // the answer is free text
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
