package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/sstark/doener/internal/job"
)

func (b *builder) addPublish() {
	b.add("jobs", &cobra.Command{Use: "publish [job]", Short: "Move finished jobs to the library, if auto_publish is off", Args: cobra.MaximumNArgs(1),
		ValidArgsFunction: completeJob(&b.path, func(j *job.Job) bool { return j.State == job.Prepared && !j.Publish })},
		func(a *app, _ *cobra.Command, args []string) error { return a.publish(args) })
}

// publish releases one or all prepared jobs.
func (a *app) publish(args []string) error {
	jobs, err := a.store.List()
	if err != nil {
		return err
	}
	if len(args) > 0 {
		j, err := a.store.Find(args[0])
		if err != nil {
			return err
		}
		if j.State != job.Prepared {
			return fmt.Errorf("job %s is %s, not prepared", j.ID, j.State)
		}
		jobs = []*job.Job{j}
	}
	n := 0
	for _, j := range jobs {
		if j.State != job.Prepared {
			continue
		}
		if _, err := a.store.Update(j.ID, func(j *job.Job) error { j.Publish = true; return nil }); err != nil {
			return err
		}
		fmt.Println(j.ID, j.Name())
		n++
	}
	if n == 0 {
		fmt.Println("Nothing is waiting to be published.")
		return nil
	}
	a.hint()
	return nil
}
