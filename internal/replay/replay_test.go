package replay

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/engine"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/makemkv"
	"github.com/sstark/doener/internal/pulse"
	"github.com/sstark/doener/internal/record"
	"github.com/sstark/doener/internal/triage"
)

type fixture struct {
	*testing.T
	c   *config.Config
	e   *engine.Engine
	srv *httptest.Server
	dir string
}

// setup has a doener with services that know two movies with the same name.
func setup(t *testing.T, change func(*config.Config)) *fixture {
	for _, k := range []string{"TMDB_API_KEY", "FANART_API_KEY", "ACOUSTID_USER_KEY", "JELLYFIN_API_KEY", "AUDIOBOOKSHELF_API_KEY"} {
		t.Setenv(k, "")
	}
	mux := http.NewServeMux()
	reply := func(path, body string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) })
	}
	reply("/search/movie", `{"results":[{"id":1,"title":"Dune","release_date":"1984-12-14"},{"id":2,"title":"Dune","release_date":"2021-09-15"}]}`)
	reply("/search/tv", `{"results":[]}`)
	reply("/movie/1", `{"id":1,"title":"Dune","release_date":"1984-12-14","runtime":137}`)
	reply("/movie/2", `{"id":2,"title":"Dune","release_date":"2021-09-15","runtime":155}`)
	reply("/api/chat", `{"message":{"content":"{\"reason\":\"sandworms\",\"choice\":0}"}}`)
	f := &fixture{T: t, srv: httptest.NewServer(mux), dir: t.TempDir()}
	t.Cleanup(f.srv.Close)
	c, err := config.Load("/nonexistent", false)
	if err != nil {
		t.Fatal(err)
	}
	c.StateDir, c.StagingDir = f.dir+"/state", f.dir+"/staging"
	c.Library.Movies, c.Library.Shows, c.Library.Music = f.dir+"/none", f.dir+"/none", f.dir+"/none"
	c.MinFreeGB = 0
	c.MakeMKV.Command, c.CD.Command = "true", "true"
	c.Encode.Enabled = false
	c.TMDB.APIKey, c.TMDB.URL = "s3cret", f.srv.URL
	c.Fanart.URL, c.AcoustID.URL, c.Identify.TheDiscDB, c.Identify.Wikidata = "", "", "", ""
	if change != nil {
		change(c)
	}
	// The queue only starts if all tools are there, but nothing here uses them.
	tools := t.TempDir()
	for _, name := range engine.Tools(c) {
		if err := os.WriteFile(filepath.Join(tools, name), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", tools)
	s, err := job.Open(c.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	if f.e, err = engine.New(c, s); err != nil {
		t.Fatal(err)
	}
	f.c = c
	return f
}

// identify has a disc identified, and returns the job.
func (f *fixture) identify(minutes float64) *job.Job {
	f.Helper()
	j := &job.Job{Kind: job.Video, State: job.Ripped, Label: "DUNE", DiscType: "DVD disc", Files: []job.File{{Name: "title_t00.mkv", Seconds: minutes * 60}}}
	if err := f.e.Store.Create(j, f.c.StagingDir); err != nil {
		f.Fatal(err)
	}
	if err := f.e.Process(f.Context()); err != nil {
		f.Fatal(err)
	}
	return j
}

// report packs the recording of a job. edit may change its files before.
func (f *fixture) report(id string, x triage.Expected, subtitles bool, edit func(dir string)) *Report {
	f.Helper()
	dir := record.Dir(f.c.StateDir, id)
	if edit != nil {
		edit(dir)
	}
	b, err := json.Marshal(x)
	if err != nil {
		f.Fatal(err)
	}
	name := filepath.Join(f.TempDir(), "r.tar.gz")
	w, err := os.Create(name)
	if err != nil {
		f.Fatal(err)
	}
	if _, err := record.Pack(w, "doener-report-"+id, dir, map[string]string{"job.json": "{}", "expected.json": string(b), "summary.txt": "Problem: x\n"}, subtitles); err != nil {
		f.Fatal(err)
	}
	if err := w.Close(); err != nil {
		f.Fatal(err)
	}
	r, err := Open(name)
	if err != nil {
		f.Fatal(err)
	}
	return r
}

func (f *fixture) replay(r *Report, o Options, want error, texts ...string) {
	f.Helper()
	var out bytes.Buffer
	if err := Run(f.Context(), r, &out, o); !errors.Is(err, want) {
		f.Errorf("got %v, want %v", err, want)
	}
	for _, text := range texts {
		if !strings.Contains(out.String(), text) {
			f.Errorf("%q is missing in\n%s", text, out.String())
		}
	}
}

func TestIdentify(t *testing.T) {
	f := setup(t, nil)
	j := f.identify(137)
	f.srv.Close() // from now on, there is only the recording
	movie := func(id int) triage.Expected {
		return triage.Expected{Problem: triage.Title, Type: "movie", TMDBID: id}
	}
	f.replay(f.report(j.ID, movie(1), false, nil), Options{}, nil, "Problem: x", "Dune (1984) (label and running time)", "now:       the same", "expected:  right")
	f.replay(f.report(j.ID, movie(2), false, nil), Options{}, ErrWrong, "expected:  wrong")
	f.replay(f.report(j.ID, triage.Expected{Problem: triage.Other}, false, nil), Options{}, nil, "the same")
	// What was recorded by an older version that did something else
	f.replay(f.report(j.ID, movie(1), false, func(dir string) {
		b, err := os.ReadFile(dir + "/" + record.Identify)
		if err != nil {
			t.Fatal(err)
		}
		b = bytes.ReplaceAll(b, []byte(`"year":1984`), []byte(`"year":1999`))
		if err := os.WriteFile(dir+"/"+record.Identify, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}), Options{}, nil, "recorded:  Dune (1999)", "DIFFERENT: Dune (1984)", "expected:  right")
	if left, _ := filepath.Glob(os.TempDir() + "/doener-replay-*"); len(left) > 0 {
		t.Error("left over:", left)
	}
}

func TestQuestion(t *testing.T) {
	f := setup(t, nil)
	j := f.identify(300) // fits neither
	x := triage.Expected{Problem: triage.Title, Type: "movie", TMDBID: 1}
	f.replay(f.report(j.ID, x, false, nil), Options{}, nil, "asks: What is this disc?", "the same", string(triage.Offered))
	x.Problem = triage.Asked // it should have known
	f.replay(f.report(j.ID, x, false, nil), Options{}, ErrWrong, string(triage.Offered))
}

func TestMissing(t *testing.T) {
	f := setup(t, nil)
	j := f.identify(137)
	r := f.report(j.ID, triage.Expected{Problem: triage.Title, Type: "movie", TMDBID: 1}, false, func(dir string) {
		if err := os.Remove(dir + "/" + record.HTTP); err != nil {
			t.Fatal(err)
		}
	})
	f.replay(r, Options{}, ErrIncomplete, "NOT IN THE RECORDING: GET "+f.srv.URL+"/search/movie", "--live")
	f.replay(r, Options{Live: f.c}, nil, "asked live", "the same", "expected:  right")
}

// The keys of this computer must not go where a report wants them to.
func TestLiveAddress(t *testing.T) {
	f := setup(t, nil)
	j := f.identify(137)
	thief := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { t.Error("asked", r.URL) }))
	defer thief.Close()
	r := f.report(j.ID, triage.Expected{}, false, func(dir string) { os.Remove(dir + "/" + record.HTTP) })
	for name, b := range r.files {
		if strings.HasSuffix(name, ".toml") {
			r.files[name] = append(bytes.ReplaceAll(b, []byte(f.srv.URL), []byte(thief.URL)), "\n"...)
			if !strings.Contains(string(r.files[name]), thief.URL) {
				t.Fatal("the address was not replaced")
			}
		}
	}
	f.replay(r, Options{Live: f.c}, nil, "asked live", "the same")
}

func TestAI(t *testing.T) {
	f := setup(t, nil)
	f.c.AI.Enabled, f.c.AI.URL = true, f.srv.URL
	var err error
	if f.e, err = engine.New(f.c, f.e.Store); err != nil {
		t.Fatal(err)
	}
	f.e.ID.Evidence = func(ctx context.Context, name string) (string, [][]byte) {
		text := strings.Repeat("The spice must flow. ", 20)
		record.From(ctx).Add(record.Evidence, map[string]any{"file": name, "characters": len(text), "private": map[string]string{"dialogue": text}})
		return text, nil
	}
	j := f.identify(300)
	f.srv.Close()
	f.replay(f.report(j.ID, triage.Expected{}, true, nil), Options{}, nil, "the same")
	r := f.report(j.ID, triage.Expected{}, false, nil)
	for name, b := range r.files {
		if bytes.Contains(b, []byte("spice")) {
			t.Error("subtitles in", name)
		}
	}
	f.replay(r, Options{}, nil, "the same", "taken in the recorded order")
}

func TestTitlesAndRip(t *testing.T) {
	f := setup(t, nil)
	b, err := os.ReadFile("../makemkv/testdata/john-wick-2.txt")
	if err != nil {
		t.Fatal(err)
	}
	disc := makemkv.ParseInfo(strings.Split(string(b), "\n"))
	choice, err := f.e.Select(t.Context(), disc, nil)
	if err != nil || choice.Guessed == 0 {
		t.Fatal(choice, err)
	}
	_, s := f.e.Records.Open(t.Context(), "261231-0001")
	s.Text(record.MakeMKV, "# now makemkvcon -r info dev:/dev/sr0\n"+string(b)+"# now exit: <nil>, <nil>\n# now makemkvcon -r mkv dev:/dev/sr0 1 /x\n")
	s.Add(record.Disc, engine.DiscRecord{Selection: choice})
	s.Close()
	start := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	var lines strings.Builder
	add := func(minutes float64, v map[string]any) {
		v["at"] = start.Add(time.Duration(minutes * float64(time.Minute)))
		b, _ := json.Marshal(v)
		fmt.Fprintf(&lines, "%s\n", b)
	}
	add(0, map[string]any{"step": pulse.Step{What: "ripping", Total: 10e9}})
	for i := range 20 {
		add(1+float64(i)/10, map[string]any{"total": (i + 1) * 1e8, "file": "x_t01.mkv", "size": i, "count": 1})
	}
	add(30, map[string]any{"end": true})
	r := f.report("261231-0001", triage.Expected{Problem: triage.Rip}, false, func(dir string) {
		if err := os.WriteFile(dir+"/"+record.Pulse, []byte(lines.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	f.replay(r, Options{}, nil, "a guess out of", "now:       the same", "Rip: ripping, 10.0 GB, took 30m0s", "stuck for")
	// Another limit, as if the code had changed
	for name, b := range r.files {
		if strings.HasSuffix(name, ".toml") {
			r.files[name] = bytes.Replace(b, []byte("max_permutations = 3"), []byte("max_permutations = 2"), 1)
		}
	}
	f.replay(r, Options{}, nil, "DIFFERENT")
}

func TestNoReport(t *testing.T) {
	name := t.TempDir() + "/x"
	pack := func(files ...string) {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		w := tar.NewWriter(z)
		for _, f := range files {
			w.WriteHeader(&tar.Header{Name: f, Mode: 0o600, Size: 2})
			w.Write([]byte("{}"))
		}
		w.Close()
		z.Close()
		if err := os.WriteFile(name, b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(name, []byte("text"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(name); err == nil {
		t.Error("accepted a text")
	}
	pack("top/other")
	if _, err := Open(name); err == nil {
		t.Error("accepted another archive")
	}
	pack("top/job.json", "../../evil")
	if r, err := Open(name); err != nil || Run(t.Context(), r, &bytes.Buffer{}, Options{}) != nil {
		t.Error(err)
	}
}
