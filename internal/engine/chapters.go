// TODO: This whole file is only a workaround for a bug in Audiobookshelf. Delete
// it once that is fixed, and whatever else has a TODO with this address:
// https://github.com/audiobookshelf/audiobookshelf/issues/2127
// See "Chapters in Audiobookshelf" in OVERVIEW.md.

package engine

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/sstark/doener/internal/audiobookshelf"
	"github.com/sstark/doener/internal/job"
)

// shelved is a published audiobook that Audiobookshelf should show completely.
type shelved struct {
	name        string
	files       []string // relative to the library
	next, until time.Time
}

// shelfWait is how long a book may take to show up while nothing is scanned.
const shelfWait = time.Minute

// chapters has Audiobookshelf renew the chapters of books that got another
// disc. It doesn't wait for a scan that is still running, but has to be called
// again. When doener is being stopped, there is only one attempt.
func (e *Engine) chapters(ctx context.Context) {
	last := ctx.Err() != nil
	ctx = context.WithoutCancel(ctx)
	var left []shelved
	for _, b := range e.shelved {
		if time.Now().Before(b.next) && !last {
			left = append(left, b)
			continue
		}
		err := e.Audiobookshelf.Refresh(ctx, b.files)
		if err == nil {
			continue
		}
		if b.until.IsZero() || errors.Is(err, audiobookshelf.ErrBusy) {
			b.until = time.Now().Add(shelfWait)
		}
		if last || time.Now().After(b.until) || errors.Is(err, audiobookshelf.ErrChapters) {
			e.notify("error", "%s: the chapters in Audiobookshelf may be incomplete: %v", b.name, err)
			continue
		}
		b.next = time.Now().Add(2 * e.poll)
		left = append(left, b)
	}
	e.shelved = left
}

// shelve remembers to check the chapters of an audiobook.
func (e *Engine) shelve(j *job.Job) {
	if e.Audiobookshelf == nil {
		return
	}
	b := shelved{name: j.Name()}
	for _, f := range j.Files {
		if rel, err := filepath.Rel(e.Config.Library.Audiobooks, f.Dest); f.Moved && err == nil {
			b.files = append(b.files, filepath.ToSlash(rel))
		}
	}
	e.shelved = append(e.shelved, b)
}
