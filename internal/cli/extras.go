package cli

import (
	"errors"
	"fmt"
	"time"

	"github.com/sstark/doener/internal/job"
)

func (b *builder) addExtras() {
	b.forJob("extras", "Get the making-ofs etc. of a movie or show that were left out",
		func(j *job.Job) bool { return checkExtras(j) == nil && !j.Extras }, (*app).extras, "mitalles")
}

func checkExtras(j *job.Job) error {
	switch {
	case j.Kind != job.Video || j.State == job.Failed:
		return errors.New("this is no movie or show")
	case j.Identity == nil:
		return errors.New("I don't know yet what it is, see: doener status")
	case j.State == job.Done && len(j.LeftOut) == 0:
		return errors.New("there are no further extras")
	}
	return nil
}

// extras asks for the extras of a movie or show. Those that are still in the
// staging area are then filed as well, the others come with the next visit of the disc.
func (a *app) extras(j *job.Job) error {
	j, err := a.store.Update(j.ID, func(j *job.Job) error {
		if err := checkExtras(j); err != nil {
			return err
		}
		if j.State == job.Prepared && !j.Extras {
			// They were skipped and have to be encoded first, but not while
			// the job is being published.
			if (j.Publish || a.config.Library.AutoPublish) && !time.Now().Before(j.RetryAt) {
				return errors.New("it is just being published; try again when it is done")
			}
			j.State, j.Error, j.Attempts, j.RetryAt = job.Ready, "", 0, time.Time{}
		}
		j.Extras = true
		j.Logf("the extras are wanted")
		return nil
	})
	if err != nil {
		return err
	}
	if j.State != job.Done {
		fmt.Println("The extras that are already here will be kept.")
	}
	if n := len(j.LeftOut); n > 0 {
		fmt.Printf("Insert %s again to get %d extras.\n", j.Name(), n)
	}
	return nil
}
