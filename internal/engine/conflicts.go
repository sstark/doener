package engine

import (
	"cmp"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/library"
)

// ours returns every library file that doener itself put there.
func (e *Engine) ours() (map[string]bool, error) {
	jobs, err := e.Store.List()
	m := map[string]bool{}
	for _, j := range jobs {
		for _, f := range j.Files {
			if f.Dest != "" {
				m[f.Dest] = true
			}
		}
		for _, p := range j.Artwork {
			m[p] = true
		}
	}
	return m, err
}

// foreign returns the first file below dir that isn't ours, or "".
func foreign(dir string, ours map[string]bool) string {
	found := ""
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !ours[path] {
			found = path
			return fs.SkipAll
		}
		return nil
	})
	return found
}

var (
	titleYear = regexp.MustCompile(`^(.*) \((\d{4})\)$`)
	episodeNo = regexp.MustCompile(`(?i)S(\d{1,2})\s?E(\d{1,3})(?:-E?(\d{1,3}))?`)
)

// conflict looks for media that the user already has, from before doener or
// from elsewhere. Those are never touched, and nothing is put next to them
// without asking.
func (e *Engine) conflict(j *job.Job) (string, error) {
	c, id := e.Config.Library, j.Identity
	ours, err := e.ours()
	if err != nil {
		return "", err
	}
	if id.Album != nil {
		for _, f := range j.Files {
			root, rel, err := library.Dest(c, j, f)
			if err != nil {
				return "", err
			}
			if dir := filepath.Dir(filepath.Join(root, rel)); rel != "" && dir != root {
				return foreign(dir, ours), nil
			}
		}
		return "", nil
	}
	root := c.Movies
	if id.Type == "tv" {
		root = c.Shows
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", library.CheckRoot(root)
	}
	wanted := map[int]bool{}
	for _, item := range id.Items {
		for _, n := range item.Episodes {
			wanted[n] = true
		}
	}
	for _, entry := range entries {
		name, year := entry.Name(), 0
		if !entry.IsDir() {
			name = name[:len(name)-len(filepath.Ext(name))]
		}
		if m := titleYear.FindStringSubmatch(name); m != nil {
			name = m[1]
			year, _ = strconv.Atoi(m[2])
		}
		if identify.Similarity(name, library.Clean(id.Title)) < 0.95 || year != 0 && id.Year != 0 && year != id.Year {
			continue
		}
		path := filepath.Join(root, entry.Name())
		if id.Type == "movie" {
			if p := foreign(path, ours); p != "" {
				return p, nil
			}
			continue
		}
		found := ""
		_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || ours[p] {
				return nil
			}
			m := episodeNo.FindStringSubmatch(d.Name())
			if m == nil {
				return nil
			}
			season, _ := strconv.Atoi(m[1])
			first, _ := strconv.Atoi(m[2])
			last, _ := strconv.Atoi(m[3])
			for n := first; n <= max(first, last); n++ {
				if season == id.Season && wanted[n] {
					found = p
					return fs.SkipAll
				}
			}
			return nil
		})
		if found != "" {
			return found, nil
		}
	}
	return "", nil
}

func existsQuestion(j *job.Job, path string) *job.Question {
	name := cmp.Or(j.SeasonName(), j.Name())
	return &job.Question{Kind: job.AskExists, Asked: time.Now(),
		Text: fmt.Sprintf("You already have %s: %s\nIt will not be changed. What about the new rip?", name, path),
		Choices: []job.Choice{
			{Label: "Leave it in the staging area", Decision: job.Decision{Park: true}},
			{Label: "Add it to the library as well", Decision: job.Decision{Add: true}},
		}}
}

// removeEmpty deletes dir and its parents up to the library, if empty.
func removeEmpty(c config.Library, dir string) {
	for dir != c.Movies && dir != c.Shows && dir != c.Music && dir != c.Audiobooks && len(dir) > 1 {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}
