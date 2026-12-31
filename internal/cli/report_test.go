package cli

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/record"
)

func unpack(t *testing.T, path string) map[string]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if err == io.EOF {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r)
		files[filepath.Base(h.Name)] = string(b)
	}
}

func TestReport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/movie/1":
			fmt.Fprint(w, `{"id":1,"title":"Dune","release_date":"1984-12-14"}`)
		case "/tv/7":
			fmt.Fprint(w, `{"id":7,"name":"The Knick","first_air_date":"2014-08-08"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	c, err := config.Load("/nonexistent", false)
	if err != nil {
		t.Fatal(err)
	}
	c.StateDir = dir
	c.TMDB.URL, c.TMDB.APIKey = srv.URL, "s3cret"
	n := 0
	try := func(j *job.Job, input string) (out string, files map[string]string, err error) {
		t.Helper()
		n++
		var b bytes.Buffer
		path := fmt.Sprintf("%s/%d.tar.gz", dir, n)
		err = (&app{config: c, out: &b, in: bufio.NewReader(strings.NewReader(input))}).report(j, path, false)
		if err == nil {
			files = unpack(t, path)
		} else if _, serr := os.Stat(path); serr == nil {
			t.Error("a report was written in spite of", err)
		}
		return b.String(), files, err
	}
	movie := &job.Job{ID: "261231-0001", Kind: job.Video, Label: "DUNE", Files: []job.File{{Title: 0}, {Title: 1}}}

	// Not recorded: no report.
	const again = "rip the disc again"
	if out, _, err := try(movie, ""); err == nil || !strings.Contains(err.Error(), again) || strings.Contains(err.Error(), "record = true") || out != "" {
		t.Error(out, err)
	}
	c.Record = false
	if _, _, err := try(movie, ""); err == nil || !strings.Contains(err.Error(), again) || !strings.Contains(err.Error(), "record = true") {
		t.Error(err)
	}
	r := record.New(dir, "", nil)
	for _, id := range []string{"261231-0001", "261231-0002"} {
		_, s := r.Open(t.Context(), id)
		s.Text(record.MakeMKV, "x")
		s.Close()
	}

	// Mistakes are asked again.
	out, files, err := try(movie, "8\n1\n\nhttps://example.org\nhttps://www.themoviedb.org/movie/99\nhttps://www.themoviedb.org/movie/1-dune\n")
	if err != nil {
		t.Fatal(out, err)
	}
	for _, want := range []string{"from 1 to 6", "not a link", "no such entry", "That is Dune (1984)", "Cause:", "makemkv.txt"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is missing in\n%s", want, out)
		}
	}
	if !strings.Contains(files["summary.txt"], "Dune (1984) https://www.themoviedb.org/movie/1\n") || !strings.Contains(files["expected.json"], `"tmdb_id": 1`) {
		t.Error(files)
	}

	// Whatever the cause seems to be, there is a report.
	for _, answer := range []string{"1\nnone\n", "3\n?\n", "4\nit stopped with s3cret\n"} {
		if out, files, err := try(movie, answer); err != nil || files["summary.txt"] == "" || strings.Contains(files["summary.txt"]+files["expected.json"], "s3cret") {
			t.Error(answer, out, files, err)
		}
	}
	// But not without answers.
	if _, _, err := try(movie, "1\n"); err == nil {
		t.Error("a report without answers")
	}

	show := &job.Job{ID: "261231-0002", Kind: job.Video, Files: []job.File{{Title: 0}, {Title: 1}, {Title: 2}},
		Identity: &job.Identity{Type: "tv", TMDBID: 7, Title: "The Knick", Season: 1, Items: map[int]job.Item{
			0: {Role: job.RoleEpisode, Episodes: []int{1}}, 1: {Role: job.RoleEpisode, Episodes: []int{2}}, 2: {Role: job.RoleExtra}}}}
	out, files, err = try(show, "2\n\n3-9\n3-4\n")
	if err != nil || !strings.Contains(files["summary.txt"], "season 1: title 0 = 3, title 1 = 4\n") {
		t.Error(out, files, err)
	}
	// The show isn't known yet.
	show.Identity = nil
	out, files, err = try(show, "2\nhttps://www.themoviedb.org/movie/1\nhttps://www.themoviedb.org/tv/7\n\n2\n0=5+6, 1=7\n")
	if err != nil || !strings.Contains(files["summary.txt"], "season 2: title 0 = 5+6, title 1 = 7\n") || !strings.Contains(out, "a movie, not a show") {
		t.Error(out, files, err)
	}

	// Audiobooks only matter if they have a directory.
	_, s := r.Open(t.Context(), "261231-0003")
	s.Text(record.Disc, "{}")
	s.Close()
	cd := &job.Job{ID: "261231-0003", Kind: job.Music}
	if out, _, _ := try(cd, ""); strings.Contains(out, "audiobook") {
		t.Error(out)
	}
	c.Library.Audiobooks = dir
	out, files, err = try(cd, "2\nyes\naudiobook\n")
	if err != nil || !strings.Contains(out, "please enter") || !strings.Contains(files["summary.txt"], "Expected:  an audiobook\n") || !strings.Contains(files["expected.json"], `"audiobook": true`) {
		t.Error(out, files, err)
	}

	// An old report stays.
	n = 2
	if err := (&app{config: c, out: io.Discard}).report(movie, dir+"/3.tar.gz", false); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Error(err)
	}
}
