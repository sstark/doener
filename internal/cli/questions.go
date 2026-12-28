package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/sstark/doener/internal/job"
)

func (b *builder) addQuestions() {
	b.add("jobs", &cobra.Command{Use: "questions", Short: "Show the open questions", Args: cobra.NoArgs},
		func(a *app, _ *cobra.Command, _ []string) error { return a.questions() })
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
