package job

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Store keeps one JSON file per job. All changes go through Update, which
// holds a file lock, so the daemon and the command line can work side by side.
type Store struct{ dir string }

func Open(stateDir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(stateDir, "jobs"), 0o755); err != nil {
		return nil, err
	}
	return &Store{stateDir}, nil
}

func (s *Store) path(id string) string { return filepath.Join(s.dir, "jobs", id+".json") }

func flock(path string, how int) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	for {
		err = unix.Flock(int(f.Fd()), how)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, unix.EINTR) {
			f.Close()
			return nil, err
		}
	}
}

// ErrRunning means that another doener process is already working.
var ErrRunning = errors.New("another doener is already running")

// LockWorker makes sure that only one process rips and files at a time.
func (s *Store) LockWorker() (release func(), err error) {
	f, err := flock(filepath.Join(s.dir, "worker.lock"), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return nil, ErrRunning
	}
	if err != nil {
		return nil, err
	}
	return func() { f.Close() }, nil
}

func (s *Store) locked(fn func() error) error {
	f, err := flock(filepath.Join(s.dir, "store.lock"), unix.LOCK_EX)
	if err != nil {
		return err
	}
	defer f.Close()
	return fn()
}

func (s *Store) write(j *Job) error {
	j.Updated = time.Now()
	b, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path(j.ID) + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(tmp, s.path(j.ID))
}

// Create assigns an ID and saves the job.
func (s *Store) Create(j *Job, stagingDir string) error {
	return s.locked(func() error {
		j.Created = time.Now()
		base := j.Created.Format("060102-1504")
		j.ID = base
		for n := 2; ; n++ {
			if _, err := os.Stat(s.path(j.ID)); errors.Is(err, os.ErrNotExist) {
				break
			}
			j.ID = fmt.Sprintf("%s-%d", base, n)
		}
		j.Dir = filepath.Join(stagingDir, j.ID)
		if err := os.MkdirAll(j.Dir, 0o755); err != nil {
			return err
		}
		return s.write(j)
	})
}

func (s *Store) read(path string) (*Job, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var j Job
	if err := json.Unmarshal(b, &j); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &j, nil
}

func (s *Store) Get(id string) (*Job, error) { return s.read(s.path(id)) }

// Find resolves an ID, or an unambiguous part of one or of a title.
func (s *Store) Find(part string) (*Job, error) {
	hits, err := s.Matches(part)
	if err != nil {
		return nil, err
	}
	if len(hits) == 1 {
		return hits[0], nil
	}
	msg := fmt.Sprintf("%q matches %d jobs:", part, len(hits))
	for _, j := range hits {
		msg += fmt.Sprintf("\n  %s  %s", j.ID, j.Name())
	}
	return nil, errors.New(msg)
}

// Matches returns all jobs with this part in their ID or, if there are none, in
// their title. It is an error if there are none at all.
func (s *Store) Matches(part string) ([]*Job, error) {
	jobs, err := s.List()
	if err != nil {
		return nil, err
	}
	var hits []*Job
	for _, j := range jobs {
		if j.ID == part {
			return []*Job{j}, nil
		}
		if strings.Contains(j.ID, part) {
			hits = append(hits, j)
		}
	}
	if len(hits) == 0 && part != "" {
		for _, j := range jobs {
			if strings.Contains(strings.ToLower(j.Name()+"\n"+j.Label+"\n"+j.DiscName), strings.ToLower(part)) {
				hits = append(hits, j)
			}
		}
	}
	if len(hits) == 0 {
		return nil, fmt.Errorf("no job %q", part)
	}
	return hits, nil
}

// Update changes a job atomically. If fn fails nothing is saved.
func (s *Store) Update(id string, fn func(*Job) error) (*Job, error) {
	var out *Job
	err := s.locked(func() error {
		j, err := s.Get(id)
		if err != nil {
			return err
		}
		if err := fn(j); err != nil {
			return err
		}
		out = j
		return s.write(j)
	})
	return out, err
}

func (s *Store) Delete(id string) error {
	return s.locked(func() error { return os.Remove(s.path(id)) })
}

// List returns all jobs, oldest first.
func (s *Store) List() ([]*Job, error) {
	paths, err := filepath.Glob(filepath.Join(s.dir, "jobs", "*.json"))
	if err != nil {
		return nil, err
	}
	var jobs []*Job
	for _, p := range paths {
		j, err := s.read(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	slices.SortFunc(jobs, func(a, b *Job) int {
		return cmp.Or(a.Created.Compare(b.Created), cmp.Compare(a.ID, b.ID))
	})
	return jobs, nil
}

// Archived finds an earlier, successful rip of the same disc.
func (s *Store) Archived(fingerprint string) (*Job, error) {
	jobs, err := s.List()
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		if fingerprint != "" && j.Fingerprint == fingerprint && j.State != Failed && j.State != Ripping {
			return j, nil
		}
	}
	return nil, nil
}
