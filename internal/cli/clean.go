package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/record"
)

func (b *builder) addClean() {
	b.forJob("clean", "Delete what is left of a job in the staging area",
		func(j *job.Job) bool { return checkClean(j) == nil && (j.State != job.Done || len(leftovers(j)) > 0) }, (*app).clean)
}

func checkClean(j *job.Job) error {
	if j.State == job.Ripping || j.State == job.Ready || j.State == job.Prepared && j.Publish {
		return fmt.Errorf("job %s is %s", j.ID, j.State)
	}
	return nil
}

func leftovers(j *job.Job) []string {
	left, _ := filepath.Glob(filepath.Join(j.Dir, "*"))
	return left
}

func (a *app) clean(j *job.Job) error {
	if err := checkClean(j); err != nil {
		return err
	}
	left := leftovers(j)
	for _, p := range left {
		fmt.Println(" ", p)
	}
	question := fmt.Sprintf("Delete these %d files", len(left))
	if j.State != job.Done {
		question += " and forget the job (it was never filed)"
	} else if len(left) == 0 {
		fmt.Println("Nothing left.")
		return nil
	}
	fmt.Print(question + "? [y/N] ")
	line, _ := a.in.ReadString('\n')
	if strings.ToLower(strings.TrimSpace(line)) != "y" {
		return nil
	}
	if err := os.RemoveAll(j.Dir); err != nil {
		return err
	}
	if j.State != job.Done {
		if err := os.RemoveAll(record.Dir(a.config.StateDir, j.ID)); err != nil {
			return err
		}
		return a.store.Delete(j.ID)
	}
	return nil
}
