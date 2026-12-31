// TODO: This whole file is only a workaround for a bug in Audiobookshelf. Delete
// it once that is fixed, and whatever else has a TODO with this address:
// https://github.com/audiobookshelf/audiobookshelf/issues/2127
// See "Chapters in Audiobookshelf" in OVERVIEW.md.

package audiobookshelf

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
)

var (
	// ErrBusy means that files are still being scanned.
	ErrBusy = errors.New("it is still scanning")
	// ErrChapters means that trying again is of no use.
	ErrChapters = errors.New("the chapters don't match the files")
)

// discDir is a directory that Audiobookshelf counts as part of the book above.
var discDir = regexp.MustCompile(`(?i)^(cd|dis[ck])\s*\d{1,3}$`)

type item struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	IsFile    bool   `json:"isFile"`
	IsMissing bool   `json:"isMissing"`
	Media     struct {
		Duration float64 `json:"duration"`
		Files    []struct {
			Metadata struct {
				Path string `json:"path"`
			} `json:"metadata"`
		} `json:"audioFiles"`
		Chapters []struct {
			End float64 `json:"end"`
		} `json:"chapters"`
	} `json:"media"`
}

func (i *item) has(files []string) bool {
	for _, f := range files {
		found := false
		for _, a := range i.Media.Files {
			found = found || strings.HasSuffix(a.Metadata.Path, "/"+f)
		}
		if !found {
			return false
		}
	}
	return true
}

// stale tells whether the chapters are of fewer or other files.
func (i *item) stale() bool {
	n := len(i.Media.Chapters)
	return n > 0 && math.Abs(i.Media.Chapters[n-1].End-i.Media.Duration) > 1
}

// Refresh makes sure that a book has chapters for all its files. Audiobookshelf
// keeps those it made from the first files when more are added, because it
// prefers what it has saved over what it finds. Without any chapters it makes
// new ones, so the old ones are deleted, but only if they don't fit.
//
// The files are those just published, relative to the library. After an error
// other than ErrChapters it can be tried again later.
func (c *Client) Refresh(ctx context.Context, files []string) error {
	if len(files) == 0 {
		return nil
	}
	dir := path.Dir(files[0])
	if discDir.MatchString(path.Base(dir)) {
		dir = path.Dir(dir)
	}
	if dir == "." {
		return nil // every file is a book of its own
	}
	// A scan that runs meanwhile could bring back the old chapters.
	var running struct {
		Tasks []struct {
			Action     string `json:"action"`
			IsFinished bool   `json:"isFinished"`
		} `json:"tasks"`
	}
	if err := c.get(ctx, "/api/tasks", &running); err != nil {
		return err
	}
	for _, t := range running.Tasks {
		if !t.IsFinished && (t.Action == "library-scan" || t.Action == "watcher-scan") {
			return ErrBusy
		}
	}
	id, err := c.find(ctx, dir)
	if err != nil {
		return err
	}
	at := "/api/items/" + url.PathEscape(id)
	var book item
	load := func() error {
		book = item{}
		return c.get(ctx, at+"?expanded=1", &book)
	}
	scan := func() error { // it waits for the end
		if _, err := c.server.Do(ctx, http.MethodPost, at+"/scan"); err != nil {
			return err
		}
		return load()
	}
	if err := load(); err != nil {
		return err
	}
	// There are no chapters if an earlier attempt was interrupted.
	if !book.has(files) || len(book.Media.Chapters) == 0 && len(book.Media.Files) > 1 {
		if err := scan(); err != nil {
			return err
		}
		if !book.has(files) {
			return fmt.Errorf("it hasn't found all files of %s yet", dir)
		}
	}
	if !book.stale() {
		return nil
	}
	if _, err := c.server.Post(ctx, at+"/chapters", map[string]any{"chapters": []any{}}); err != nil {
		return err
	}
	if err := scan(); err != nil {
		return err
	}
	if len(book.Media.Chapters) == 0 && len(book.Media.Files) > 1 || book.stale() {
		return ErrChapters
	}
	return nil
}

// find returns the ID of the book in a directory. The server may see the
// library at another place, so only the end of the path is compared.
func (c *Client) find(ctx context.Context, dir string) (string, error) {
	books, err := c.books(ctx)
	if err != nil {
		return "", err
	}
	const limit = 500
	for _, l := range books {
		for page := 0; ; page++ {
			var items struct {
				Results []item `json:"results"`
			}
			if err := c.get(ctx, fmt.Sprintf("/api/libraries/%s/items?minified=1&limit=%d&page=%d", url.PathEscape(l.ID), limit, page), &items); err != nil {
				return "", err
			}
			for _, i := range items.Results {
				if !i.IsFile && !i.IsMissing && strings.HasSuffix(i.Path, "/"+dir) {
					return i.ID, nil
				}
			}
			if len(items.Results) < limit {
				break
			}
		}
	}
	return "", fmt.Errorf("it hasn't found %s yet", dir)
}
