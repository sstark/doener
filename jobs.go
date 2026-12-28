package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sstark/doener/internal/engine"
	"github.com/sstark/doener/internal/job"
)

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

func (a *app) undo(j *job.Job) error {
	j, err := engine.Undo(a.store, a.config.Library, j.ID)
	if err != nil {
		return err
	}
	fmt.Printf("%s is back in %s. Now tell me what it is: doener answer %s\n", j.Label, j.Dir, j.ID)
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
		return a.store.Delete(j.ID)
	}
	return nil
}
