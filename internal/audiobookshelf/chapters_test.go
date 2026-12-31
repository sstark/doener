// TODO: This whole file is only a workaround for a bug in Audiobookshelf. Delete
// it once that is fixed, and whatever else has a TODO with this address:
// https://github.com/audiobookshelf/audiobookshelf/issues/2127
// See "Chapters in Audiobookshelf" in OVERVIEW.md.

package audiobookshelf

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRefresh has a server that, like the real one, only makes chapters if it
// has none.
func TestRefresh(t *testing.T) {
	one, two := "Me/Mine/1-01 - A.flac", "Me/Mine/2-01 - A.flac"
	for _, c := range []struct {
		name, dir, task string
		known, chapters int // files that are already there, and chapters
		noMaking        bool
		files           []string
		posts           string
		err             error // or any, if other
		other           string
	}{
		{name: "complete", known: 2, chapters: 2},
		{name: "stale", known: 2, chapters: 1, posts: "chapters scan"},
		{name: "not scanned yet", known: 1, chapters: 1, posts: "scan chapters scan"},
		{name: "interrupted", known: 2, posts: "scan"},
		{name: "one file has none", known: 1, files: []string{one}},
		{name: "never has any", known: 2, noMaking: true, posts: "scan"},
		{name: "doesn't help", known: 2, chapters: 1, noMaking: true, posts: "chapters scan", err: ErrChapters},
		{name: "scan is running", task: "library-scan", known: 2, chapters: 1, err: ErrBusy},
		{name: "watcher is waiting", task: "watcher-scan", known: 2, chapters: 1, err: ErrBusy},
		{name: "other task", task: "encode-m4b", known: 2, chapters: 1, posts: "chapters scan"},
		{name: "not there", dir: "/books/Me/Not Mine", other: "hasn't found Me/Mine"},
		{name: "file not there", known: 2, chapters: 2, files: []string{"Me/Mine/3-01 - A.flac"}, posts: "scan", other: "hasn't found all files"},
		{name: "directories for discs", known: 2, chapters: 1, files: []string{"Me/Mine/CD 1/01 - A.flac"}, posts: "scan", other: "hasn't found all files of Me/Mine yet"},
		{name: "no directory", files: []string{"A.flac"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var posts []string
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/tasks", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"tasks":[{"action":%q},{"action":"library-scan","isFinished":true}]}`, c.task)
			})
			mux.HandleFunc("GET /api/libraries", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"libraries":[{"id":"b","mediaType":"book"}]}`)
			})
			mux.HandleFunc("GET /api/libraries/b/items", func(w http.ResponseWriter, r *http.Request) {
				if r.FormValue("page") == "0" { // a full one, so there has to be another
					fmt.Fprint(w, `{"results":[{"id":"gone","path":"/old/Me/Mine","isMissing":true}`+strings.Repeat(`,{"id":"x","path":"/books/x"}`, 499)+`]}`)
					return
				}
				dir := c.dir
				if dir == "" {
					dir = "/books/Me/Mine"
				}
				fmt.Fprintf(w, `{"results":[{"id":"1","path":%q}]}`, dir)
			})
			mux.HandleFunc("GET /api/items/1", func(w http.ResponseWriter, _ *http.Request) {
				var files, chapters []string
				for _, f := range []string{one, two}[:c.known] {
					files = append(files, fmt.Sprintf(`{"metadata":{"path":"/books/%s"}}`, f))
				}
				for i := range c.chapters {
					chapters = append(chapters, fmt.Sprintf(`{"end":%d}`, 60*(i+1)))
				}
				fmt.Fprintf(w, `{"id":"1","media":{"duration":%d.01,"audioFiles":[%s],"chapters":[%s]}}`, 60*c.known, strings.Join(files, ","), strings.Join(chapters, ","))
			})
			mux.HandleFunc("POST /api/items/1/scan", func(http.ResponseWriter, *http.Request) {
				posts = append(posts, "scan")
				c.known = 2
				if c.chapters == 0 && !c.noMaking {
					c.chapters = 2
				}
			})
			mux.HandleFunc("POST /api/items/1/chapters", func(w http.ResponseWriter, r *http.Request) {
				posts = append(posts, "chapters")
				if b, _ := io.ReadAll(r.Body); string(b) != `{"chapters":[]}` || r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("got %s", b)
				}
				c.chapters = 0
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			a, err := New(srv.URL, "secret")
			if err != nil {
				t.Fatal(err)
			}
			if c.files == nil {
				c.files = []string{one, two}
			}
			err = a.Refresh(t.Context(), c.files)
			if c.other != "" {
				if err == nil || !strings.Contains(err.Error(), c.other) {
					t.Errorf("%v instead of %q", err, c.other)
				}
			} else if !errors.Is(err, c.err) {
				t.Errorf("%v instead of %v", err, c.err)
			}
			if got := strings.Join(posts, " "); got != c.posts {
				t.Errorf("did %q instead of %q", got, c.posts)
			}
		})
	}
}
