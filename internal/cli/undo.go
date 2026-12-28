package cli

import (
	"fmt"

	"github.com/sstark/doener/internal/engine"
	"github.com/sstark/doener/internal/job"
)

func (b *builder) addUndo() {
	b.forJob("undo", "Take a job back out of the library and ask what it is",
		func(j *job.Job) bool { return j.State == job.Done }, (*app).undo)
}

func (a *app) undo(j *job.Job) error {
	j, err := engine.Undo(a.store, a.config.Library, j.ID)
	if err != nil {
		return err
	}
	fmt.Printf("%s is back in %s. Now tell me what it is: doener answer %s\n", j.Label, j.Dir, j.ID)
	return nil
}
