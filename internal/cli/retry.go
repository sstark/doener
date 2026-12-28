package cli

import (
	"cmp"
	"errors"
	"fmt"
	"time"

	"github.com/sstark/doener/internal/job"
)

func (b *builder) addRetry() {
	b.forJob("retry", "Identify or file a job again, or get titles that are missing",
		func(j *job.Job) bool { return checkRetry(j) == nil }, (*app).retry)
}

func checkRetry(j *job.Job) error {
	switch {
	case j.State == job.Done && len(j.Missing()) > 0:
		return nil
	case j.State == job.Ripping || j.State == job.Done:
		return fmt.Errorf("job %s is %s", j.ID, j.State)
	case len(j.Files) == 0:
		return errors.New("nothing was ripped; insert the disc again")
	}
	return nil
}

func (a *app) retry(j *job.Job) error {
	j, err := a.store.Update(j.ID, func(j *job.Job) error {
		if err := checkRetry(j); err != nil {
			return err
		}
		if len(j.Missing()) > 0 {
			j.Refetch = true
			if j.State == job.Done || j.State == job.Prepared {
				j.Logf("the missing titles are wanted")
				return nil // the rest is fine
			}
		}
		switch {
		case j.Identity != nil && (j.Question == nil || j.Question.Kind == job.AskExists):
			j.State = job.Ready
		default:
			j.State = job.Ripped
		}
		j.Question, j.Error, j.Attempts, j.RetryAt = nil, "", 0, time.Time{}
		j.Logf("retry")
		return nil
	})
	if err != nil {
		return err
	}
	if n := len(j.Missing()); n > 0 {
		fmt.Printf("Insert %s again to get what is missing (%d titles). Only that will be ripped.\n", cmp.Or(j.DiscName, j.Label), n)
	}
	if j.State != job.Done && j.State != job.Prepared {
		a.hint()
	}
	return nil
}
