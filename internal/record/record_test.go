package record

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func unpack(t *testing.T, b []byte) map[string]string {
	z, err := gzip.NewReader(bytes.NewReader(b))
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
		files[h.Name] = string(b)
	}
}

func TestRecord(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/poster" {
			w.Header().Set("Content-Type", "image/jpeg")
		}
		io.WriteString(w, "answer to "+r.URL.Path)
	}))
	defer srv.Close()
	dir := t.TempDir()
	r := New(dir, "home = '/home/me'\n", []string{"s3cret", "<removed>", "/home/me", "~"})

	ctx, s := r.Start(context.Background())
	get := func(ctx context.Context, method, path, body string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer s3cret")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := io.ReadAll(resp.Body); string(b) != "answer to "+strings.Split(path, "?")[0] {
			t.Errorf("%s: got %s", path, b)
		}
		resp.Body.Close()
	}
	get(ctx, "GET", "/early?api_key=abc&hello=me+example.org&x=1", "")
	r.Write([]byte("before the job\n"))
	if _, err := os.Stat(dir + "/records"); err == nil {
		t.Error("something was saved without a job")
	}
	s.Bind("261231-0001")
	get(ctx, "POST", "/late", "with s3cret in /home/me/x")
	get(ctx, "GET", "/poster", "")
	get(WithPrivate(ctx, []byte("spoken words"), true), "POST", "/ai", "spoken words and pictures")
	get(context.Background(), "GET", "/unrelated", "")

	_, other := r.Open(context.Background(), "261231-0002")
	r.Write([]byte("261231-0001: first\n"))
	r.Write([]byte("261231-0002: second\n"))
	r.Write([]byte("261231-0001-2: another job\n"))
	r.Write([]byte("for all, s3cret\n"))
	other.Close()
	s.Close()
	s.Text(Log, "after the end\n") // must do no harm
	r.Write([]byte("261231-0001: afterwards\n"))

	for _, private := range []bool{false, true} {
		var b bytes.Buffer
		if _, err := Pack(&b, "top", Dir(dir, "261231-0001"), map[string]string{"job.json": "{}"}, private); err != nil {
			t.Fatal(err)
		}
		files := unpack(t, b.Bytes())
		if got := files["top/log.txt"]; got != "before the job\n261231-0001: first\nfor all, <removed>\n261231-0001: afterwards\n" {
			t.Errorf("log: %q", got)
		}
		all := ""
		for _, f := range files {
			all += f
		}
		for text, want := range map[string]bool{"s3cret": false, "/home/me": false, "api_key=abc": false, "example.org": false, "/unrelated": false,
			"answer to /poster": false, "answer to /early": true, "answer to /late": true, "x=1": true, "~/x": true,
			"spoken words": private, "answer to /ai": private, "and pictures": false, "body_hash": true} {
			if strings.Contains(all, text) != want {
				t.Errorf("private %v: %q: want %v in\n%s", private, text, want, all)
			}
		}
	}

	r.Merge("261231-0001", "261231-0002")
	if _, err := os.Stat(Dir(dir, "261231-0002") + "/261231-0001/log.txt"); err != nil {
		t.Error(err)
	}
}

// Turned off, everything is nil.
func TestOff(t *testing.T) {
	var r *Recorder
	ctx, s := r.Start(context.Background())
	_, _ = r.Open(ctx, "x")
	s.Bind("x")
	s.Text(Log, "x")
	s.Add(Log, 1)
	s.Close()
	r.Merge("a", "b")
	if From(ctx) != nil {
		t.Error("there is a session")
	}
}

func TestDiscarded(t *testing.T) {
	dir := t.TempDir()
	r := New(dir, "", nil)
	_, s := r.Start(context.Background())
	s.Text(MakeMKV, "a disc that was archived before\n")
	s.Close()
	if left, _ := os.ReadDir(dir); len(left) > 0 {
		t.Error(left)
	}
}
