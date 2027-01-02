package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sstark/doener/internal/audiobookshelf"
	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/discdb"
	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/jellyfin"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/makemkv"
	"github.com/sstark/doener/internal/musicbrainz"
	"github.com/sstark/doener/internal/pulse"
	"github.com/sstark/doener/internal/udf/udftest"
)

// services fakes TMDB, fanart.tv, MusicBrainz and the Cover Art Archive.
func services(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	reply := func(path, body string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, strings.ReplaceAll(body, "HOST", "http://"+r.Host))
		})
	}
	reply("/tmdb/search/movie", `{"results":[{"id":1,"title":"Dune","release_date":"1984-12-14"},{"id":2,"title":"Dune","release_date":"2021-09-15"}]}`)
	reply("/tmdb/movie/1", `{"id":1,"title":"Dune","release_date":"1984-12-14","runtime":40}`)
	reply("/tmdb/movie/2", `{"id":2,"title":"Dune","release_date":"2021-09-15","runtime":75}`)
	reply("/tmdb/search/tv", `{"results":[{"id":7,"name":"The Knick","first_air_date":"2014-08-08"}]}`)
	reply("/tmdb/tv/7", `{"id":7,"name":"The Knick","first_air_date":"2014-08-08","seasons":[{"season_number":1},{"season_number":2}]}`)
	reply("/tmdb/tv/7/external_ids", `{"tvdb_id":70}`)
	reply("/tmdb/tv/7/season/1", `{"episodes":[
		{"episode_number":1,"name":"Method and Madness","runtime":30,"guest_stars":[{"name":"Anna One"},{"name":"Bert One"},{"name":"Carl One"}]},
		{"episode_number":2,"name":"Mr. Paris Shoes","runtime":30,"guest_stars":[{"name":"Anna Two"},{"name":"Bert Two"},{"name":"Carl Two"}]},
		{"episode_number":3,"name":"The Busy Flea","runtime":30,"crew":[{"name":"Dora Three","job":"Director"}],"guest_stars":[{"name":"Anna Three"}]}]}`)
	reply("/fanart/movies/1", `{"movieposter":[{"url":"HOST/img/de","lang":"de","likes":"9"},{"url":"HOST/img/en","lang":"en","likes":"1"}]}`)
	reply("/fanart/tv/70", `{"tvposter":[{"url":"HOST/img/show","lang":"en","likes":"1"}],"seasonposter":[{"url":"HOST/img/s2","season":"2"},{"url":"HOST/img/s1","season":"1"}]}`)
	reply("/img/", "picture")
	const release = `{"id":"r1","title":"Hunger's Teeth","date":"1994","country":"DE","artist-credit":[{"name":"5uu's","artist":{"id":"a1"}}],
		"release-group":{"id":"g1","first-release-date":"1994-01-01"},"media":[{"position":1,"track-count":2,"tracks":[
		{"position":1,"title":"Well... Not Chickenshit","recording":{"id":"x1"}},{"position":2,"title":"Mangate / Reprise","recording":{"id":"x2"}}]}]}`
	// A double album in two editions. Its first disc was also sold alone.
	album := func(id, title, country, group string, media ...string) string {
		return fmt.Sprintf(`{"id":%q,"title":%q,"date":"1990","country":%q,"artist-credit":[{"name":"Duo","artist":{"id":"a2"}}],
			"release-group":{"id":%q,"first-release-date":"1990"},"media":[%s]}`, id, title, country, group, strings.Join(media, ","))
	}
	medium := func(n int, disc string) string {
		return fmt.Sprintf(`{"position":%d,"format":"CD","track-count":2,"discs":[{"id":%q}],"tracks":[
			{"position":1,"title":"Song %[1]d.1","length":%[3]d,"recording":{"id":"y"}},{"position":2,"title":"Song %[1]d.2","length":%[4]d,"recording":{"id":"z"}}]}`, n, disc, 4667+(n-1)*15333, 6667+(n-1)*11333)
	}
	sets := map[string]string{
		"single": album("single", "One", "DE", "gs", medium(1, "set1")),
		"box":    album("box", "Double", "US", "gd", medium(1, "set1"), medium(2, "set2")),
		"other":  album("other", "Double (Remastered)", "DE", "gd", medium(1, "x"), medium(2, "set2b")),
	}
	for id, body := range sets {
		reply("/mb/release/"+id, body)
	}
	reply("/mb/discid/set1", `{"id":"set1","releases":[`+sets["single"]+","+sets["box"]+`]}`)
	reply("/mb/discid/set2", `{"id":"set2","releases":[`+sets["single"]+","+sets["box"]+`]}`)
	reply("/mb/discid/set2b", `{"id":"set2b","releases":[`+sets["other"]+`]}`)
	secret := `{"id":"secret","title":"Secret","artist-credit":[{"name":"Duo"}],"media":[{"position":1,"track-count":2,
		"pregap":{"position":0,"title":"Psst","recording":{"id":"p"}},"tracks":[{"position":1,"title":"A"},{"position":2,"title":"B"}]}]}`
	reply("/mb/release/secret", secret)
	reply("/mb/discid/hidden", `{"id":"hidden","releases":[`+secret+`]}`)
	for id, kind := range map[string]string{"book": "Audiobook", "drama": "Audio drama", "poems": "Spokenword"} {
		body := fmt.Sprintf(`{"id":%q,"title":%[1]q,"artist-credit":[{"name":"Jane Doe","joinphrase":" read by "},{"name":"John Roe"}],
			"release-group":{"id":"g-%[1]s","secondary-types":[%q]},"media":[{"position":1,"track-count":2,"tracks":[{"position":1,"title":"A"},{"position":2,"title":"B"}]}]}`, id, kind)
		reply("/mb/release/"+id, body)
		reply("/mb/discid/"+id, `{"id":"`+id+`","releases":[`+body+`]}`)
	}
	reply("/mb/discid/-", `{"releases":[`+sets["box"]+`]}`) // without a disc ID
	reply("/mb/discid/none", `{"releases":[]}`)
	reply("/mb/discid/none2", `{"releases":[]}`)
	reply("/mb/release", `{"releases":[]}`)
	mux.HandleFunc("/mb/discid/{id}", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"id":%q,"releases":[%s]}`, r.PathValue("id"), release)
	})
	reply("/mb/release/r1", release)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

type fixture struct {
	*testing.T
	e   *Engine
	dir string
}

func setup(t *testing.T) *fixture {
	t.Parallel()
	srv := services(t)
	dir := t.TempDir()
	c, err := config.Load("/nonexistent", false)
	if err != nil {
		t.Fatal(err)
	}
	c.StateDir, c.StagingDir = dir+"/state", dir+"/staging"
	c.Library.Movies, c.Library.Shows, c.Library.Music = dir+"/movies", dir+"/shows", dir+"/music"
	for _, d := range []string{c.StagingDir, c.Library.Movies, c.Library.Shows, c.Library.Music} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c.MinFreeGB = 0
	c.Encode.Enabled = false
	c.Library.MovieExtras, c.Library.ShowExtras = true, true
	c.AI.Enabled = false
	c.Languages.Usual, c.Languages.OnlyUsual = []string{"de", "en"}, true
	c.Identify.TheDiscDB, c.Identify.Wikidata = "", ""
	c.Identify.TrustDiscOrder = false
	c.AcoustID.URL = ""
	c.TMDB.APIKey, c.TMDB.URL = "k", srv.URL+"/tmdb"
	c.Fanart.APIKey, c.Fanart.URL = "k", srv.URL+"/fanart"
	c.MusicBrainz.URL, c.MusicBrainz.CoverArtURL = srv.URL+"/mb", srv.URL+"/caa"
	c.MakeMKV.Command = dir + "/makemkvcon"
	s, err := job.Open(c.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(c, s)
	if err != nil {
		t.Fatal(err)
	}
	e.poll = 50 * time.Millisecond
	return &fixture{t, e, dir}
}

// writeScript writes an executable. Nothing may be started meanwhile: a process
// of a parallel test would inherit the open file, which then can't be executed
// ("text file busy").
func writeScript(path, text string) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(path, []byte(text), 0o755)
}

// disc installs a makemkvcon that serves titles of the given lengths.
func (f *fixture) disc(label string, minutes ...int) {
	f.Helper()
	src := f.TempDir()
	info := fmt.Sprintf("CINFO:1,6206,\"DVD disc\"\nCINFO:32,0,\"%s\"\n", label)
	for i, m := range minutes {
		name := fmt.Sprintf("title_t%02d.mkv", i)
		info += fmt.Sprintf("TINFO:%d,9,0,\"%d:%02d:00\"\nTINFO:%[1]d,11,0,\"1000\"\nTINFO:%[1]d,27,0,\"%[4]s\"\n", i, m/60, m%60, name)
		out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=s=64x36:r=1", "-t", fmt.Sprint(m*60),
			"-c:v", "mpeg2video", "-strict", "-1", src+"/"+name).CombinedOutput() // only one frame per second, which is much faster
		if err != nil {
			f.Fatalf("%v: %s", err, out)
		}
	}
	if err := os.WriteFile(src+"/info", []byte(info), 0o644); err != nil {
		f.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in\n*\" info \"*) cat %[1]s/info;;\n*\" mkv \"*) for d; do :; done; cp %[1]s/*.mkv \"$d\"; echo 'PRGV:1,65536,65536';;\nesac\n", src)
	if err := writeScript(f.e.Config.MakeMKV.Command, script); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) rip() {
	f.Helper()
	if err := f.e.ripVideo(context.Background(), "/dev/null"); err != nil {
		f.Fatal(err)
	}
}

// work empties the queue and returns the newest job.
func (f *fixture) work() *job.Job {
	f.Helper()
	f.e.drain(context.Background())
	jobs, err := f.e.Store.List()
	if err != nil || len(jobs) == 0 {
		f.Fatal("no jobs", err)
	}
	return jobs[len(jobs)-1]
}

func (f *fixture) want(j *job.Job, s job.State) {
	f.Helper()
	if j.State != s {
		b, _ := json.MarshalIndent(j, "", " ")
		f.Fatalf("want state %s: %s", s, b)
	}
}

func (f *fixture) exists(paths ...string) {
	f.Helper()
	for _, p := range paths {
		if !exists(filepath.Join(f.dir, p)) {
			out, _ := exec.Command("find", f.dir, "-type", "f").Output()
			f.Fatalf("%s is missing in:\n%s", p, out)
		}
	}
}

func TestMovie(t *testing.T) {
	f := setup(t)
	f.disc("DUNE", 38, 40, 3) // same title twice: only the running time tells
	f.rip()
	j := f.work()
	f.want(j, job.NeedsInput) // which of the two versions?
	if j.Question.Kind != job.AskVersions || len(j.Question.Choices) != 3 {
		t.Fatalf("%+v", j.Question)
	}
	if _, err := identify.Answer(f.e.Store, f.e.Config.Languages, j.ID, "all"); err != nil {
		t.Fatal(err)
	}
	j = f.work()
	f.want(j, job.Done)
	f.exists("movies/Dune (1984)/Dune (1984).mkv", "movies/Dune (1984)/Dune (1984) - Version 2.mkv",
		"movies/Dune (1984)/extras/DUNE - title 02.mkv", "movies/Dune (1984)/poster.jpg")
	if exists(j.Dir) {
		t.Error("staging directory is left")
	}

	// The same disc again is not ripped.
	f.rip()
	if jobs, _ := f.e.Store.List(); len(jobs) != 1 {
		t.Error("duplicate was ripped")
	}

	// It was the wrong movie.
	if _, err := Undo(f.e.Store, f.e.Config.Library, j.ID); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(f.dir + "/movies"); len(left) > 0 {
		t.Error("undo left", left)
	}
	if _, err := identify.Answer(f.e.Store, f.e.Config.Languages, j.ID, "movie Something Else (1999)"); err != nil {
		t.Fatal(err)
	}
	f.want(f.work(), job.NeedsInput)
	for _, bad := range []string{"keep 0", "keep 3", "keep 1, 1", "keep x", "9"} { // 3 is all of them
		if _, err := identify.Answer(f.e.Store, f.e.Config.Languages, j.ID, bad); err == nil {
			t.Error("accepted", bad)
		}
	}
	// Parked questions can still be answered.
	for _, a := range []string{"park", "keep 1, 2=Uncut"} {
		if _, err := identify.Answer(f.e.Store, f.e.Config.Languages, j.ID, a); err != nil {
			t.Fatal(err)
		}
	}
	f.want(f.work(), job.Done)
	f.exists("movies/Something Else (1999)/Something Else (1999).mkv", "movies/Something Else (1999)/Something Else (1999) - Uncut.mkv")
}

func TestOneVersion(t *testing.T) {
	f := setup(t)
	f.disc("DUNE", 40, 52)
	f.rip()
	j := f.work()
	f.want(j, job.NeedsInput)
	if _, err := identify.Answer(f.e.Store, f.e.Config.Languages, j.ID, "2"); err != nil {
		t.Fatal(err)
	}
	j = f.work()
	f.want(j, job.Done)
	if j.Files[0].Moved || !j.Files[1].Moved || exists(j.Dir) {
		t.Errorf("%+v", j.Files)
	}
	f.exists("movies/Dune (1984)/Dune (1984).mkv")
	if files, _ := filepath.Glob(f.dir + "/movies/Dune (1984)/*.mkv"); len(files) != 1 {
		t.Error(files)
	}
	// Taking it back leaves only the version that was kept.
	j, err := Undo(f.e.Store, f.e.Config.Library, j.ID)
	if err != nil || len(j.Files) != 1 {
		t.Error(j, err)
	}
}

func TestChangeAnswer(t *testing.T) {
	f := setup(t)
	f.disc("DUNE", 40, 52)
	f.rip()
	j := f.work()
	f.want(j, job.NeedsInput)
	first := j.Question
	if _, err := f.e.Store.Update(j.ID, func(j *job.Job) error {
		j.Warnings = []string{"title 0: audio language de is missing", "title 1 is incomplete", "other"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stale := f.get(j.ID)
	f.answer(j.ID, "keep 2=Long")
	f.want(f.get(j.ID), job.Ready)
	if w := f.get(j.ID).OpenWarnings(); strings.Join(w, ", ") != "title 1 is incomplete, other" {
		t.Error(w)
	}
	if _, err := identify.Answer(f.e.Store, f.e.Config.Languages, j.ID, "keep 7"); err == nil {
		t.Error("accepted a title that isn't there")
	}
	f.want(f.get(j.ID), job.Ready) // the old answer still counts

	// Asked again, while the engine still has the job in its list.
	stale.State = job.Ready
	j, err := f.e.Store.Update(j.ID, func(j *job.Job) error { return identify.Reopen(j, f.e.Config.Languages) })
	if err != nil {
		t.Fatal(err)
	}
	if len(j.Question.Choices) != 3 || j.Question.Choices[0].Label != first.Choices[0].Label || len(j.OpenWarnings()) != 3 {
		t.Errorf("%+v", j)
	}
	if err := f.e.prepare(context.Background(), stale); err != nil {
		t.Fatal(err)
	}
	f.want(f.work(), job.NeedsInput)

	f.answer(j.ID, "2")
	f.answer(j.ID, "1") // directly
	f.e.Config.Library.AutoPublish = false
	j = f.work()
	f.want(j, job.Prepared)
	if j.Identity.Items[0].Role != job.RoleMain || j.Identity.Items[1].Role != job.RoleDrop {
		t.Errorf("%+v", j.Identity.Items)
	}
	j.State = job.Ready // as after a failed encoding
	if err := identify.Reopen(j, f.e.Config.Languages); err == nil || !strings.Contains(err.Error(), "too late") {
		t.Error(err)
	}
}

func TestShow(t *testing.T) {
	f := setup(t)
	f.disc("THE_KNICK_S1_D1", 60, 30, 30, 5)
	f.rip()
	j := f.work()
	f.want(j, job.NeedsInput) // the order is only a guess without AI
	if _, err := identify.Answer(f.e.Store, f.e.Config.Languages, j.ID, "1=2, 2=1"); err != nil {
		t.Fatal(err)
	}
	j = f.work()
	f.want(j, job.Done)
	f.exists("shows/The Knick/Season 01/The Knick S01E01 - Method and Madness.mkv",
		"shows/The Knick/Season 01/The Knick S01E02 - Mr. Paris Shoes.mkv",
		"shows/The Knick/Season 01/extras/THE_KNICK_S1_D1 - title 03.mkv",
		"shows/The Knick/poster.jpg", "shows/The Knick/season01-poster.jpg",
		"staging/"+j.ID+"/title_t00.mkv") // "play all" is kept back

	// The next disc continues where this one ended.
	f.e.Config.Identify.TrustDiscOrder = true
	f.disc("THE_KNICK_S1_D2", 31)
	f.rip()
	f.want(f.work(), job.Done)
	f.exists("shows/The Knick/Season 01/The Knick S01E03 - The Busy Flea.mkv")
	if s := f.get(j.ID).Identity.Episodes(); s != "episodes 1–2 of 3" {
		t.Error(s)
	}

	// Taking back the first disc keeps the artwork, as the show is still there.
	if _, err := Undo(f.e.Store, f.e.Config.Library, j.ID); err != nil {
		t.Fatal(err)
	}
	f.exists("shows/The Knick/poster.jpg", "shows/The Knick/Season 01/The Knick S01E03 - The Busy Flea.mkv")
}

func TestLibraryUnavailable(t *testing.T) {
	f := setup(t)
	f.disc("DUNE", 40)
	f.rip()
	f.e.Config.Library.Movies += "-unmounted"
	j := f.work()
	f.want(j, job.Prepared) // everything else gets done
	if j.RetryAt.IsZero() || !strings.Contains(j.Error, "not mounted") {
		t.Error(j.Error)
	}
}

// Whatever the user already has must stay exactly as it is.
func TestExistingMedia(t *testing.T) {
	f := setup(t)
	old := f.dir + "/movies/Dune (1984)/Dune (1984).mkv"
	episode := f.dir + "/shows/The Knick/Season1/The Knick S01E01.mkv"
	for _, p := range []string{old, episode} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("precious"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	list := func() string {
		out, _ := exec.Command("find", f.dir+"/movies", f.dir+"/shows", "-printf", "%p %s %T@\n").Output()
		return string(out)
	}
	before := list()

	f.disc("DUNE", 40)
	f.rip()
	movie := f.work()
	f.want(movie, job.NeedsInput)
	f.e.Config.Identify.TrustDiscOrder = true
	f.disc("THE_KNICK_S1_D1", 30, 31)
	f.rip()
	f.want(f.work(), job.NeedsInput)
	if after := list(); after != before {
		t.Fatalf("library changed without being asked:\n%s\n%s", before, after)
	}

	if _, err := identify.Answer(f.e.Store, f.e.Config.Languages, movie.ID, "2"); err != nil {
		t.Fatal(err)
	}
	f.work()
	f.exists("movies/Dune (1984)/Dune (1984) - Version 2.mkv")
	if b, _ := os.ReadFile(old); string(b) != "precious" {
		t.Error("existing movie was changed")
	}
	if exists(f.dir + "/movies/Dune (1984)/poster.jpg") {
		t.Error("artwork was added to somebody else's directory")
	}
}

func TestManualPublish(t *testing.T) {
	f := setup(t)
	f.e.Config.Library.AutoPublish = false
	scans, code := 0, http.StatusNoContent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/Library/Refresh" {
			scans++
			if !exists(f.dir + "/movies/Dune (1984)/Dune (1984).mkv") {
				t.Error("scanned too early")
			}
		}
		w.WriteHeader(code)
	}))
	defer srv.Close()
	var err error
	if f.e.Jellyfin, err = jellyfin.New(srv.URL, "k"); err != nil {
		t.Fatal(err)
	}
	f.disc("DUNE", 40)
	f.rip()
	j := f.work()
	f.want(j, job.Prepared)
	if scans != 0 {
		t.Error("scanned before publishing")
	}
	if left, _ := os.ReadDir(f.dir + "/movies"); len(left) > 0 {
		t.Error("published without permission")
	}
	f.e.update(j.ID, func(j *job.Job) { j.Publish = true })
	f.want(f.work(), job.Done)
	f.exists("movies/Dune (1984)/Dune (1984).mkv", "movies/Dune (1984)/poster.jpg")
	if scans != 1 {
		t.Error(scans, "scans")
	}

	// A server that is broken doesn't keep the movie from being done.
	if _, err := Undo(f.e.Store, f.e.Config.Library, j.ID); err != nil {
		t.Fatal(err)
	}
	code = http.StatusInternalServerError
	f.answer(j.ID, "tmdb movie 1")
	f.want(f.work(), job.Prepared)
	f.e.update(j.ID, func(j *job.Job) { j.Publish = true })
	f.want(f.work(), job.Done)
	if scans != 2 {
		t.Error(scans, "scans")
	}
}

func TestScanOnce(t *testing.T) {
	f := setup(t)
	f.e.Config.Library.AutoPublish = false
	f.e.Config.Library.Music = f.dir + "/unmounted"
	scans := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		scans++
		for _, m := range []string{"Dune (1984)", "Dune (2021)"} {
			if !exists(f.dir + "/movies/" + m + "/" + m + ".mkv") {
				t.Error("scanned before", m)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	var err error
	if f.e.Jellyfin, err = jellyfin.New(srv.URL, "k"); err != nil {
		t.Fatal(err)
	}
	f.disc("DUNE", 40)
	f.rip()
	f.disc("DUNE", 75)
	f.rip()
	cd := f.cd("abc-", nil) // can't be published, which must not hold up the scan
	f.work()
	jobs, _ := f.e.Store.List()
	for _, j := range jobs {
		f.want(j, job.Prepared)
		f.e.update(j.ID, func(j *job.Job) { j.Publish = true })
	}
	f.work()
	f.want(f.get(cd.ID), job.Prepared)
	f.work() // nothing new
	if scans != 1 {
		t.Error(scans, "scans")
	}
}

func TestEncode(t *testing.T) {
	f := setup(t)
	f.e.Config.Encode.Enabled = true
	f.e.Config.Encode.Encoder, f.e.Config.Encode.Preset = "x265", "ultrafast"
	f.e.Config.Encode.OriginalDir = f.dir + "/originals"
	if err := os.Mkdir(f.dir+"/originals", 0o755); err != nil {
		t.Fatal(err)
	}
	f.disc("DUNE", 41)
	f.rip()
	f.want(f.work(), job.Done) // a DVD is passed through by default
	if m, _ := filepath.Glob(f.dir + "/originals/*"); len(m) != 0 {
		t.Error("DVD was encoded")
	}
	if _, err := Undo(f.e.Store, f.e.Config.Library, f.work().ID); err != nil {
		t.Fatal(err)
	}

	f.e.Config.Encode.Passthrough = nil
	f.disc("DUNE", 40)
	f.rip()
	f.want(f.work(), job.Done)
	path := f.dir + "/movies/Dune (1984)/Dune (1984).mkv"
	out, _ := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name", "-of", "csv=p=0", path).Output()
	if strings.TrimSpace(string(out)) != "hevc" {
		t.Errorf("codec %s", out)
	}
	if _, err := Undo(f.e.Store, f.e.Config.Library, f.work().ID); err != nil {
		t.Fatal(err)
	}
	if m, _ := filepath.Glob(f.dir + "/originals/*/title_t00.mkv"); len(m) != 1 {
		t.Error("original is gone")
	}
}

// cd adds a ripped CD with two tracks.
func (f *fixture) cd(discID string, text *job.CDText) *job.Job {
	f.Helper()
	j := &job.Job{Kind: job.Music, State: job.Ripped, Label: "audio CD", CDText: text,
		TOC:   &job.TOC{First: 1, Last: 2, Leadout: 1000, Offsets: []int{150, 500}, DiscID: discID},
		Files: []job.File{{Name: "track01.wav", Title: 1}, {Name: "track02.wav", Title: 2}}}
	if strings.HasPrefix(discID, "set2") { // the second disc has other lengths
		j.TOC.Offsets, j.TOC.Leadout = []int{150, 1650}, 3000
	}
	if err := f.e.Store.Create(j, f.e.Config.StagingDir); err != nil {
		f.Fatal(err)
	}
	for _, x := range j.Files {
		if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine", "-t", "1", "-ar", "44100", "-ac", "2", abs(j, x.Name)).CombinedOutput(); err != nil {
			f.Fatalf("%v: %s", err, out)
		}
	}
	return j
}

func (f *fixture) answer(id, text string) {
	f.Helper()
	if _, err := identify.Answer(f.e.Store, f.e.Config.Languages, id, text); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) get(id string) *job.Job {
	f.Helper()
	jobs, _ := f.e.Store.List()
	for _, j := range jobs {
		if j.ID == id {
			return j
		}
	}
	f.Fatal("no job", id)
	return nil
}

func TestMusic(t *testing.T) {
	f := setup(t)
	j := f.cd("abc-", nil)
	f.want(f.work(), job.Done)
	path := "music/5uu's/Hunger's Teeth/02 - Mangate - Reprise.flac"
	f.exists(path)
	title := func(p string) string {
		out, _ := exec.Command("metaflac", "--show-tag=TITLE", "--show-tag=MUSICBRAINZ_ALBUMID", filepath.Join(f.dir, p)).Output()
		return strings.TrimSpace(string(out))
	}
	if got := title(path); got != "TITLE=Mangate / Reprise\nMUSICBRAINZ_ALBUMID=r1" {
		t.Error(got)
	}
	if _, err := Undo(f.e.Store, f.e.Config.Library, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := identify.Answer(f.e.Store, f.e.Config.Languages, j.ID, "album Me / Mine (2001)"); err != nil {
		t.Fatal(err)
	}
	f.want(f.work(), job.Done)
	if got := title("music/Me/Mine/02 - Track 2.flac"); got != "TITLE=Track 2" {
		t.Error(got)
	}
}

func (f *fixture) books() {
	f.e.Config.Library.Audiobooks = f.dir + "/books"
	if err := os.Mkdir(f.dir+"/books", 0o755); err != nil {
		f.Fatal(err)
	}
}

func TestAudiobook(t *testing.T) {
	f := setup(t)
	f.cd("book", nil)
	f.want(f.work(), job.Done)
	f.exists("music/Jane Doe read by John Roe/book/01 - A.flac") // without a directory for them
	f.books()
	f.cd("drama", nil)
	f.want(f.work(), job.Done)
	f.exists("books/Jane Doe/drama/01 - A.flac")
	out, _ := exec.Command("metaflac", "--show-tag=ARTIST", "--show-tag=ALBUMARTIST", "--show-tag=COMPOSER", "--show-tag=GENRE", f.dir+"/books/Jane Doe/drama/01 - A.flac").Output()
	if string(out) != "ARTIST=Jane Doe\nALBUMARTIST=Jane Doe\nCOMPOSER=John Roe\nGENRE=Audiobook\n" {
		t.Errorf("%s", out)
	}
	j := f.cd("poems", nil)
	f.want(f.work(), job.Done)
	f.exists("music/Jane Doe read by John Roe/poems/01 - A.flac")
	undo := func() {
		t.Helper()
		if _, err := Undo(f.e.Store, f.e.Config.Library, j.ID); err != nil {
			t.Fatal(err)
		}
	}
	undo()
	f.answer(j.ID, "1") // the same, but an audiobook
	f.work()
	f.want(f.get(j.ID), job.Done)
	f.exists("books/Jane Doe/poems/02 - B.flac")
	undo()
	if exists(f.dir + "/books/Jane Doe/poems") {
		t.Error("directory is left")
	}
	f.answer(j.ID, "music")
	f.work()
	f.want(f.get(j.ID), job.Done)
	f.exists("music/Jane Doe read by John Roe/poems/02 - B.flac")
	f.e.Config.Library.Audiobooks = ""
	undo()
	f.answer(j.ID, "audiobook")
	f.work()
	f.want(f.get(j.ID), job.NeedsInput)
}

// TestScanKinds has every server only hear about what it is for.
func TestScanKinds(t *testing.T) {
	f := setup(t)
	f.books()
	var got []string
	// TODO: only for the workaround in chapters.go; without it, every request can get
	// the list of libraries: https://github.com/audiobookshelf/audiobookshelf/issues/2127
	busy, end := 1, 60 // the chapters are of the first file only, until they are deleted
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			got = append(got, r.URL.Path)
		}
		switch r.URL.Path {
		case "/api/tasks":
			if busy--; busy >= 0 {
				fmt.Fprint(w, `{"tasks":[{"action":"library-scan"}]}`)
				return
			}
			fmt.Fprint(w, `{"tasks":[]}`)
		case "/api/libraries/b/items":
			fmt.Fprint(w, `{"results":[{"id":"1","path":"/audiobooks/Jane Doe/drama"}]}`)
		case "/api/items/1/chapters":
			end = 120
		case "/api/items/1":
			fmt.Fprintf(w, `{"id":"1","media":{"duration":120,"chapters":[{"end":%d}],"audioFiles":[
				{"metadata":{"path":"/audiobooks/Jane Doe/drama/01 - A.flac"}},{"metadata":{"path":"/audiobooks/Jane Doe/drama/02 - B.flac"}}]}}`, end)
		default:
			fmt.Fprint(w, `{"libraries":[{"id":"b","mediaType":"book"},{"id":"p","mediaType":"podcast"}]}`)
		}
	}))
	defer srv.Close()
	var err error
	if f.e.Jellyfin, err = jellyfin.New(srv.URL, "k"); err != nil {
		t.Fatal(err)
	}
	if f.e.Audiobookshelf, err = audiobookshelf.New(srv.URL, "k"); err != nil {
		t.Fatal(err)
	}
	check := func(what string, want ...string) {
		t.Helper()
		f.want(f.work(), job.Done)
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q instead of %q", what, got, want)
		}
		got = nil
	}
	f.cd("poems", nil)
	check("music")
	f.cd("drama", nil)
	check("audiobook", "/api/libraries/b/scan", "/api/items/1/chapters", "/api/items/1/scan") // TODO: only the first one after https://github.com/audiobookshelf/audiobookshelf/issues/2127
	f.disc("DUNE", 40)
	f.rip()
	check("movie", "/Library/Refresh")
}

func TestAudiobookSet(t *testing.T) {
	f := setup(t)
	f.books()
	text := func(title string) *job.CDText {
		return &job.CDText{Artist: "Me", Title: title, Titles: map[int]string{1: "A", 2: "B"}}
	}
	one := f.cd("none", text("Mine (Disc 1)")) // nothing tells what it is
	f.want(f.work(), job.Done)
	if _, err := Undo(f.e.Store, f.e.Config.Library, one.ID); err != nil {
		t.Fatal(err)
	}
	f.answer(one.ID, "audiobook")
	f.work()
	f.cd("none2", text("Mine (Disc 2)")) // follows the first one
	f.work()
	f.exists("books/Me/Mine/1-01 - A.flac", "books/Me/Mine/2-01 - A.flac")
}

func TestManyLanguages(t *testing.T) {
	f := setup(t)
	f.disc("DUNE", 40)
	// Put audio in five languages into the "disc".
	script, _ := os.ReadFile(f.e.Config.MakeMKV.Command)
	src := filepath.Dir(strings.Fields(strings.SplitAfter(string(script), "cp ")[1])[0])
	tone := f.dir + "/tone.mka" // repeated, because encoding 40 minutes takes long
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=r=48000", "-t", "9.6", "-c:a", "ac3", "-b:a", "64k", tone).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	args := []string{"-v", "error", "-y", "-i", src + "/title_t00.mkv", "-stream_loop", "-1", "-i", tone, "-t", "2400", "-map", "0"}
	info := ""
	for i, l := range []string{"eng", "ger", "fre", "jpn", "cze"} {
		args = append(args, "-map", "1", fmt.Sprintf("-metadata:s:a:%d", i), "language="+l)
		info += fmt.Sprintf("SINFO:0,%d,1,6202,\"Audio\"\nSINFO:0,%[1]d,3,0,\"%[2]s\"\n", i+1, l)
	}
	info += "SINFO:0,9,1,6202,\"Audio\"\nSINFO:0,9,3,0,\"swe\"\n" // which "MakeMKV" leaves out
	out, err := exec.Command("ffmpeg", append(args, "-c", "copy", src+"/new.mkv")...).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := os.Rename(src+"/new.mkv", src+"/title_t00.mkv"); err != nil {
		t.Fatal(err)
	}
	old, _ := os.ReadFile(src + "/info")
	if err := os.WriteFile(src+"/info", append(old, info...), 0o644); err != nil {
		t.Fatal(err)
	}
	f.rip()
	j := f.work()
	f.want(j, job.NeedsInput)
	if j.Question.Kind != job.AskLanguages || len(j.Warnings) != 1 || !strings.Contains(j.Warnings[0], "language sv is missing") {
		t.Fatalf("%+v %v", j.Question, j.Warnings)
	}
	if _, err := identify.Answer(f.e.Store, f.e.Config.Languages, j.ID, "keep it"); err == nil {
		t.Error("accepted a language that isn't there")
	}
	if _, err := identify.Answer(f.e.Store, f.e.Config.Languages, j.ID, "keep de, fre"); err != nil {
		t.Fatal(err)
	}
	f.want(f.work(), job.Done)
	langs, _ := exec.Command("ffprobe", "-v", "error", "-select_streams", "a", "-show_entries", "stream_tags=language", "-of", "csv=p=0",
		f.dir+"/movies/Dune (1984)/Dune (1984).mkv").Output()
	if got := strings.Fields(string(langs)); strings.Join(got, " ") != "ger fre" {
		t.Error(got)
	}
}

func TestAlbumSet(t *testing.T) {
	f := setup(t)
	one, two := f.cd("set1", nil), f.cd("set2", nil)
	f.work()
	f.want(f.get(one.ID), job.NeedsInput)
	f.want(f.get(two.ID), job.NeedsInput)
	f.answer(one.ID, "mb 00000000-0000-0000-0000-000000000000")
	f.work() // unknown to MusicBrainz, so it asks again
	f.want(f.get(one.ID), job.NeedsInput)
	if _, err := f.e.Store.Update(one.ID, func(j *job.Job) error {
		j.State, j.Question, j.Decision = job.Ripped, nil, job.Decision{Type: "music", ReleaseID: "box"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.work()
	f.want(f.get(one.ID), job.Done)
	f.want(f.get(two.ID), job.Done) // without another question
	f.exists("music/Duo/Double/1-01 - Song 1.1.flac", "music/Duo/Double/2-02 - Song 2.2.flac")
	out, _ := exec.Command("metaflac", "--show-tag=DISCNUMBER", "--show-tag=DISCTOTAL", f.dir+"/music/Duo/Double/2-02 - Song 2.2.flac").Output()
	if string(out) != "DISCNUMBER=2\nDISCTOTAL=2\n" {
		t.Errorf("%s", out)
	}
}

func TestAlbumSetEditions(t *testing.T) {
	f := setup(t)
	one := f.cd("set1", &job.CDText{Artist: "Duo", Title: "Double"})
	f.work()
	f.want(f.get(one.ID), job.Done)
	jobs, _ := f.e.Store.List()
	if m := identify.Missing(jobs, f.get(one.ID).Identity); len(m) != 1 || m[0] != 2 {
		t.Error(m)
	}
	two := f.cd("set2b", nil) // only known from another edition
	f.work()
	if a := f.get(two.ID).Identity.Album; a.ReleaseID != "box" || a.Disc != 2 {
		t.Errorf("%+v", a)
	}
	f.exists("music/Duo/Double/2-01 - Song 2.1.flac")
}

func TestTextSet(t *testing.T) {
	f := setup(t)
	text := func(title string) *job.CDText {
		return &job.CDText{Artist: "Me", Title: title, Titles: map[int]string{1: "A", 2: "B"}}
	}
	f.cd("none", text("Mine (Disc 1)"))
	f.want(f.work(), job.Done)
	two := f.cd("none2", text("Mine (Disc 1)")) // a misprint
	f.want(f.work(), job.NeedsInput)
	f.answer(two.ID, "disc 2")
	f.want(f.work(), job.Done)
	three := f.cd("none2", nil)
	f.want(f.work(), job.NeedsInput)
	f.answer(three.ID, "album Me / Mine (2001) disc 3/3")
	f.want(f.work(), job.Done)
	f.exists("music/Me/Mine/1-01 - A.flac", "music/Me/Mine/2-01 - A.flac", "music/Me/Mine/3-01 - Track 1.flac")
}

func TestMovieParts(t *testing.T) {
	f := setup(t)
	f.disc("DUNE_DISC_1", 20, 2) // of 40 minutes
	f.rip()
	j := f.work()
	f.want(j, job.NeedsInput)
	if j.Question.Kind == job.AskWork {
		f.answer(j.ID, "tmdb movie 1")
		j = f.work()
		f.want(j, job.NeedsInput)
	}
	if j.Question.Kind != job.AskPart {
		t.Fatalf("%+v", j.Question)
	}
	f.answer(j.ID, "ok")
	f.want(f.work(), job.Done)
	f.disc("DUNE_DISC_2", 21)
	f.rip()
	j = f.work()
	if j.State == job.NeedsInput && j.Question.Kind == job.AskWork {
		f.answer(j.ID, "tmdb movie 1")
		j = f.work()
	}
	f.want(j, job.NeedsInput)
	f.answer(j.ID, "part 2")
	f.want(f.work(), job.Done)
	f.exists("movies/Dune (1984)/Dune (1984) - part1.mkv", "movies/Dune (1984)/Dune (1984) - part2.mkv")
}

// Titles can have the right length in spite of read errors.
func TestReadErrors(t *testing.T) {
	const (
		harmless = "Error 'Scsi error - ILLEGAL REQUEST:INVALID FIELD IN CDB' occurred while issuing SCSI command AD010 to device 'x'"
		format   = "Error 'Scsi error - MEDIUM ERROR:L-EC UNCORRECTABLE ERROR' occurred while reading '/VIDEO_TS/%s' at offset '20480'"
	)
	known, unknown := fmt.Sprintf(format, "VTS_01_1.VOB"), fmt.Sprintf(format, "OTHER.VOB")
	for name, c := range map[string]struct {
		messages, want []string
	}{
		"harmless": {[]string{harmless}, nil},
		"known":    {[]string{harmless, known, known}, []string{"the disc has read errors: look for dirt or scratches 15–18 mm from the hole", known}},
		"unknown":  {[]string{unknown}, []string{"the disc has read errors: there may be glitches", unknown}},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.disc("DUNE", 40)
			dev := f.dir + "/sr0"
			image := udftest.DVD(t)
			if err := os.WriteFile(dev, image, 0o644); err != nil {
				t.Fatal(err)
			}
			old, err := os.ReadFile(f.e.Config.MakeMKV.Command)
			if err != nil {
				t.Fatal(err)
			}
			var msgs string
			for _, m := range c.messages {
				msgs += fmt.Sprintf("MSG:2003,0,3,\"%s\"\n", m)
			}
			if err := os.WriteFile(f.dir+"/messages", []byte(msgs), 0o644); err != nil {
				t.Fatal(err)
			}
			script := strings.Replace(string(old), "echo 'PRGV", "cat "+f.dir+"/messages; echo 'PRGV", 1)
			if err := writeScript(f.e.Config.MakeMKV.Command, script); err != nil {
				t.Fatal(err)
			}
			if err := f.e.ripVideo(context.Background(), dev); err != nil {
				t.Fatal(err)
			}
			jobs, _ := f.e.Store.List()
			f.want(jobs[0], job.Ripped)
			if !slices.Equal(jobs[0].Warnings, c.want) {
				t.Errorf("%q", jobs[0].Warnings)
			}
		})
	}
}

func TestCopyFirst(t *testing.T) {
	f := setup(t)
	f.disc("DUNE", 40, 38, 2)
	// Turn it into a Blu-ray in a drive.
	dev := f.dir + "/sr0"
	if err := os.WriteFile(dev, make([]byte, 2000), 0o644); err != nil { // titles are 3 * 1000
		t.Fatal(err)
	}
	old, _ := os.ReadFile(f.e.Config.MakeMKV.Command)
	src := filepath.Dir(strings.Fields(strings.SplitAfter(string(old), "cp ")[1])[0])
	info, _ := os.ReadFile(src + "/info")
	info = []byte(strings.Replace(string(info), "DVD disc", "Blu-ray disc", 1) + "DRV:3,2,999,12,\"BD-RE\",\"DUNE\",\"" + dev + "\"\n")
	if err := os.WriteFile(src+"/info", info, 0o644); err != nil {
		t.Fatal(err)
	}
	install := func(backup string) {
		script := fmt.Sprintf(`#!/bin/sh
echo "$*" >>%[1]s/calls
case "$*" in
*" info file:"*) grep -v ^DRV %[1]s/info;;
*" info "*) cat %[1]s/info;;
*" --decrypt backup disc:3 "*) for d; do :; done; %[2]s;;
*" mkv "*) for d; do :; done; cp %[1]s/*.mkv "$d";;
*) exit 1;;
esac
`, src, backup)
		if err := writeScript(f.e.Config.MakeMKV.Command, script); err != nil {
			t.Fatal(err)
		}
	}
	for backup, want := range map[string]string{
		`mkdir "$d" && echo x >"$d/x"`: "file:",
		`mkdir "$d"; exit 1`:           "dev:",
	} {
		install(backup)
		os.Remove(src + "/calls")
		f.e.Force = true
		if err := f.e.ripVideo(context.Background(), dev); err != nil {
			t.Fatal(err)
		}
		calls, _ := os.ReadFile(src + "/calls")
		if !strings.Contains(string(calls), "backup") || !strings.Contains(string(calls), " mkv "+want) {
			t.Errorf("%s", calls)
		}
		jobs, _ := f.e.Store.List()
		j := jobs[len(jobs)-1]
		f.want(j, job.Ripped)
		if len(j.Files) != 3 || exists(filepath.Join(j.Dir, copyDir)) {
			t.Errorf("%+v", j.Files)
		}
	}
	// Without any overlap there is nothing to gain.
	if err := os.WriteFile(dev, make([]byte, 4000), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Remove(src + "/calls")
	if err := f.e.ripVideo(context.Background(), dev); err != nil {
		t.Fatal(err)
	}
	if calls, _ := os.ReadFile(src + "/calls"); strings.Contains(string(calls), "backup") {
		t.Errorf("%s", calls)
	}
}

func TestMatchTitles(t *testing.T) {
	title := func(id int, source string, audio ...string) makemkv.Title {
		return makemkv.Title{ID: id, Seconds: 10143, Segments: "1", Chapters: 20, Source: source, Audio: audio}
	}
	for name, c := range map[string]struct {
		wanted, local []makemkv.Title
		want          string
	}{
		"playlist":   {[]makemkv.Title{title(1, "a.mpls"), title(2, "b.mpls")}, []makemkv.Title{title(1, "b.mpls"), title(2, "a.mpls")}, "2 1"},
		"languages":  {[]makemkv.Title{title(1, "", "ger"), title(2, "", "jpn")}, []makemkv.Title{title(1, "", "jpn"), title(2, "", "ger")}, "2 1"},
		"one of two": {[]makemkv.Title{title(2, "", "ger")}, []makemkv.Title{title(1, "", "jpn"), title(2, "", "ger")}, "2"},
		// The first one must not take what fits the second one better.
		"best first": {[]makemkv.Title{title(1, "", "fre"), title(2, "", "ger")}, []makemkv.Title{title(1, "", "ger"), title(2, "", "jpn")}, "2 1"},
		"missing":    {[]makemkv.Title{title(1, ""), title(2, "")}, []makemkv.Title{title(1, "")}, "the copy of the disc has no title 2"},
	} {
		var got []string
		found, err := matchTitles(c.wanted, c.local)
		if err != nil {
			got = append(got, err.Error())
		}
		for _, t := range found {
			got = append(got, fmt.Sprint(t.ID))
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%s: %s, want %s", name, s, c.want)
		}
	}
}

func TestWatchSize(t *testing.T) {
	f := setup(t)
	j := &job.Job{Kind: job.Video, State: job.Ripping}
	if err := f.e.Store.Create(j, f.e.Config.StagingDir); err != nil {
		t.Fatal(err)
	}
	// What is in the copy of the disc doesn't count.
	if err := os.MkdirAll(filepath.Join(j.Dir, copyDir), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name string, n int) {
		if err := os.WriteFile(filepath.Join(j.Dir, name), make([]byte, n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(copyDir+"/x", 5e6)
	write("a.mkv", 1e6)
	synctest.Test(t, func(t *testing.T) { // the time in here isn't real
		_, stop := f.e.follow(watched{id: j.ID, dir: j.Dir, Step: pulse.Step{What: "ripping", Total: 100e6}})
		time.Sleep(6 * time.Second)
		write("b.mkv", 24e6)
		time.Sleep(25 * time.Second)
		stop()
	})
	if p := f.get(j.ID).Progress; !strings.HasPrefix(p, "ripping 25%, 1 MB/s, 1 min left") {
		t.Error(p)
	}
}

func TestFollowStuck(t *testing.T) {
	f := setup(t)
	j := &job.Job{Kind: job.Video, State: job.Ripping}
	if err := f.e.Store.Create(j, f.e.Config.StagingDir); err != nil {
		t.Fatal(err)
	}
	write := func(n int) {
		if err := os.WriteFile(filepath.Join(j.Dir, "x_t01.mkv"), make([]byte, n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const damage = "Error 'Scsi error - MEDIUM ERROR:L-EC UNCORRECTABLE ERROR' occurred while reading '/BDMV/STREAM/00003.m2ts' at offset '4000000'"
	synctest.Test(t, func(t *testing.T) {
		mkv, stop := f.e.follow(watched{id: j.ID, dir: j.Dir, Step: pulse.Step{What: "ripping", Total: 20e6,
			Titles: []makemkv.Title{{ID: 1, Bytes: 10e6, Segments: "3"}, {ID: 2, Bytes: 10e6, Segments: "4"}},
			Failed: makemkv.Unread([]string{damage})}})
		write(2e6)
		time.Sleep(10 * time.Second)
		mkv.Problem(damage)
		mkv.Problem("Failed to do something harmless")
		time.Sleep(4 * time.Minute)
		if p := f.get(j.ID).Progress; p != "ripping 10%, stuck for 4 min" {
			t.Error(p)
		}
		write(5e6)
		time.Sleep(10 * time.Second)
		stop()
	})
	r := f.get(j.ID).Rip
	if r == nil || r.Title != 1 || r.Number != 1 || r.Of != 2 || r.FailedAt != 4e6 || r.FileBytes != 5e6 || r.Errors != 1 {
		t.Fatalf("%+v", r)
	}
	if len(r.History) < 4 || len(r.History) > 7 {
		t.Error(r.History)
	}
}

// oneByOne replaces makemkvcon by one that saves one title at a time. It
// returns the file that lists them.
func (f *fixture) oneByOne() string {
	f.Helper()
	old, _ := os.ReadFile(f.e.Config.MakeMKV.Command)
	src := filepath.Dir(strings.Fields(strings.SplitAfter(string(old), "cp ")[1])[0])
	script := fmt.Sprintf(`#!/bin/sh
case "$*" in
*" info "*) cat %[1]s/info;;
*" mkv dev:/dev/null "[0-9]*) echo "$6" >>%[1]s/calls; cp "%[1]s/title_t0$6.mkv" "$7";;
*) exit 1;;
esac
`, src)
	if err := writeScript(f.e.Config.MakeMKV.Command, script); err != nil {
		f.Fatal(err)
	}
	return src + "/calls"
}

// Titles that could not be read are ripped from the disc later, and only those.
func TestMissingTitles(t *testing.T) {
	for name, published := range map[string]bool{"published": true, "not published": false} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.e.Config.Library.AutoPublish = published
			f.e.Config.Identify.TrustDiscOrder = true
			f.disc("THE_KNICK_S1_D1", 30, 30, 30)
			good, err := os.ReadFile(f.e.Config.MakeMKV.Command)
			if err != nil {
				t.Fatal(err)
			}
			src := filepath.Dir(strings.Fields(strings.SplitAfter(string(good), "cp ")[1])[0])
			// The first time, title 1 can't be read.
			if err := os.Rename(src+"/title_t01.mkv", src+"/bad"); err != nil {
				t.Fatal(err)
			}
			if !published {
				// This time MakeMKV leaves a part of it, which has no length yet.
				part, err := exec.Command("ffmpeg", "-v", "error", "-i", src+"/bad", "-t", "600", "-c", "copy", "-f", "matroska", "-live", "1", "-").Output()
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(src+"/title_t01.mkv", part, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			f.rip()
			j := f.work()
			if m := j.Missing(); !slices.Equal(m, []int{1}) || len(j.Files) != 2 {
				t.Fatal(m, j.Files, j.Warnings)
			}
			f.rip() // not without being asked
			if _, err := f.e.Store.Update(j.ID, func(j *job.Job) error { j.Refetch = true; return nil }); err != nil {
				t.Fatal(err)
			}
			calls := f.oneByOne()
			if err := os.WriteFile(calls, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			// It still can't be read.
			_ = f.e.ripVideo(context.Background(), "/dev/null")
			if old := f.get(j.ID); !old.Refetch || len(old.Missing()) != 1 || len(old.Files) != 2 {
				t.Fatalf("%+v", old)
			}
			if err := os.Rename(src+"/bad", src+"/title_t01.mkv"); err != nil {
				t.Fatal(err)
			}
			f.rip()
			if got, _ := os.ReadFile(calls); string(got) != "1\n1\n" {
				t.Errorf("%q", got)
			}
			last := f.work()
			old := f.get(j.ID)
			if old.Refetch || len(old.Missing()) != 0 {
				t.Errorf("%+v", old)
			}
			if published {
				if last.ID == j.ID || last.Identity == nil || last.Identity.TMDBID != 7 || last.Identity.Season != 1 {
					t.Errorf("%+v", last)
				}
				// The missing one keeps its place, and so do the others.
				if !slices.Equal(last.Identity.Items[1].Episodes, []int{2}) || !slices.Equal(old.Identity.Items[2].Episodes, []int{3}) {
					t.Errorf("%+v %+v", last.Identity.Items, old.Identity.Items)
				}
				f.exists("shows/The Knick/Season 01/The Knick S01E01 - Method and Madness.mkv",
					"shows/The Knick/Season 01/The Knick S01E02 - Mr. Paris Shoes.mkv",
					"shows/The Knick/Season 01/The Knick S01E03 - The Busy Flea.mkv")
				return
			}
			f.want(old, job.Prepared)
			if len(old.Warnings) != 0 {
				t.Error(old.Warnings)
			}
			if len(old.Files) != 3 {
				t.Fatal(old.Files)
			}
			for i, file := range old.Files {
				if !exists(abs(old, file.Name)) || !slices.Equal(old.Identity.Items[file.Title].Episodes, []int{i + 1}) {
					t.Errorf("%s: %+v", file.Name, old.Identity.Items[file.Title])
				}
			}
		})
	}
}

func TestMovieExtras(t *testing.T) {
	f := setup(t)
	f.e.Config.Library.MovieExtras = false
	f.disc("DUNE", 75, 3, 4) // Dune (2021)
	calls := f.oneByOne()
	f.rip()
	j := f.work()
	f.want(j, job.Done)
	if got, _ := os.ReadFile(calls); string(got) != "0\n" || len(j.LeftOut) != 2 {
		t.Errorf("%s %v", got, j.LeftOut)
	}
	f.rip() // nothing to do
	if _, err := f.e.Store.Update(j.ID, func(j *job.Job) error { j.Extras = true; return nil }); err != nil {
		t.Fatal(err)
	}
	f.rip()
	f.want(f.work(), job.Done)
	if got, _ := os.ReadFile(calls); string(got) != "0\n1\n2\n" {
		t.Errorf("%s", got)
	}
	f.exists("movies/Dune (2021)/Dune (2021).mkv", "movies/Dune (2021)/extras/DUNE - title 01.mkv", "movies/Dune (2021)/extras/DUNE - title 02.mkv")
	f.rip() // and that was all
	if jobs, _ := f.e.Store.List(); len(jobs) != 2 {
		t.Error(len(jobs))
	}
}

func TestShowExtras(t *testing.T) {
	f := setup(t)
	f.e.Config.Library.ShowExtras = false
	f.e.Config.Identify.TrustDiscOrder = true
	f.disc("THE_KNICK_S1_D1", 30, 30, 5, 4)
	f.rip()
	j := f.work()
	f.want(j, job.Done)
	f.exists("shows/The Knick/Season 01/The Knick S01E01 - Method and Madness.mkv")
	if len(j.LeftOut) != 2 || exists(j.Dir) || exists(f.dir+"/shows/The Knick/Season 01/extras") {
		t.Errorf("%v", j.LeftOut)
	}
	f.rip() // nothing to do
	if _, err := f.e.Store.Update(j.ID, func(j *job.Job) error { j.Extras = true; return nil }); err != nil {
		t.Fatal(err)
	}
	calls := f.oneByOne()
	f.rip()
	f.want(f.work(), job.Done)
	if got, _ := os.ReadFile(calls); string(got) != "2\n3\n" {
		t.Errorf("%s", got)
	}
	f.exists("shows/The Knick/Season 01/extras/THE_KNICK_S1_D1 - title 02.mkv", "shows/The Knick/Season 01/extras/THE_KNICK_S1_D1 - title 03.mkv")
	f.rip() // and that was all
	if jobs, _ := f.e.Store.List(); len(jobs) != 2 {
		t.Error(len(jobs))
	}
}

// Extras that are asked for during the encoding must not be filed without it.
func TestExtrasWhileEncoding(t *testing.T) {
	f := setup(t)
	f.e.Config.Library.ShowExtras, f.e.Config.Library.AutoPublish = false, false
	f.e.Config.Identify.TrustDiscOrder = true
	f.e.Config.Encode.Enabled, f.e.Config.Encode.Passthrough = true, nil
	f.e.Config.Encode.Command = f.dir + "/HandBrakeCLI"
	// It copies the title, and waits for a sign before it does so.
	script := `#!/bin/sh
[ "$1" = --help ] && exit
while [ $# -gt 0 ]; do case $1 in -i) in=$2;; -o) out=$2;; esac; shift; done
touch ` + f.dir + `/started
until [ -e ` + f.dir + `/go ]; do sleep 0.05; done
cp "$in" "$out"
`
	if err := writeScript(f.e.Config.Encode.Command, script); err != nil {
		t.Fatal(err)
	}
	f.disc("THE_KNICK_S1_D1", 30, 30, 5)
	f.rip()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.e.drain(context.Background())
	}()
	for range 600 {
		if exists(f.dir + "/started") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	jobs, err := f.e.Store.List()
	if err != nil || len(jobs) != 1 {
		t.Fatal(jobs, err)
	}
	if _, err := f.e.Store.Update(jobs[0].ID, func(j *job.Job) error { j.Extras = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.dir+"/go", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	<-done
	j := f.get(jobs[0].ID)
	f.want(j, job.Prepared)
	for _, file := range j.Files {
		if !file.Encoded {
			t.Errorf("title %d is not encoded", file.Title)
		}
	}
}

func TestSideBySide(t *testing.T) {
	f := setup(t)
	f.e.Config.Encode.Enabled = true
	f.e.Config.Encode.Passthrough = nil
	f.e.Config.Encode.Command = f.dir + "/HandBrakeCLI" // one that takes forever
	script := "#!/bin/sh\n[ \"$1\" = --help ] && exit\necho x >>" + f.dir + "/started\nexec sleep 600\n"
	if err := writeScript(f.e.Config.Encode.Command, script); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		f.e.work(ctx, make(chan struct{}))
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	wait := func(what string, ok func() bool) {
		t.Helper()
		for range 300 {
			if ok() {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("waited in vain for ", what)
	}
	state := func(id string) job.State { return f.get(id).State }
	newest := func() string {
		jobs, _ := f.e.Store.List()
		return jobs[len(jobs)-1].ID
	}

	f.disc("DUNE", 40)
	f.rip()
	wait("the encoder", func() bool { return exists(f.dir + "/started") })
	f.disc("DUNE", 40, 38) // two versions
	f.rip()
	two := newest()
	wait("the question", func() bool { return state(two) == job.NeedsInput })
	cd := f.cd("abc-", nil)
	wait("the CD", func() bool { return state(cd.ID) == job.Done })
	f.answer(two, "all") // has to wait for the other movie now
	time.Sleep(2 * f.e.poll)
	if b, _ := os.ReadFile(f.dir + "/started"); string(b) != "x\n" || state(two) != job.Ready || f.get(two).Started {
		t.Errorf("%q %s", b, state(two))
	}
}

func TestCovers(t *testing.T) {
	f := setup(t)
	mux := http.NewServeMux()
	for path, body := range map[string]string{"/release/single/front-250": "single", "/release-group/gd/front-250": "double"} {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) })
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	f.e.ID.MB = musicbrainz.New(f.e.Config.MusicBrainz.URL, srv.URL)
	j := f.cd("set1", nil)
	f.want(f.work(), job.NeedsInput)
	j = f.get(j.ID)
	// The second release has no cover of its own, so it gets that of the album.
	for i, want := range []string{"single", "double"} {
		if b, err := os.ReadFile(ChoicePreview(j, i+1)); string(b) != want {
			t.Errorf("choice %d (%s): %q %v", i+1, j.Question.Choices[i].Label, b, err)
		}
	}
}

func TestAskSeason(t *testing.T) {
	f := setup(t)
	f.disc("THE_KNICK", 30, 30, 30)
	f.rip()
	j := f.work()
	f.want(j, job.NeedsInput)
	if q := j.Question; q.Kind != job.AskSeason || len(q.Choices) != 2 {
		t.Errorf("%+v", q)
	}
}

func TestHiddenTrack(t *testing.T) {
	f := setup(t)
	dir := t.TempDir()
	rip := func(script string) (*job.File, string) {
		t.Helper()
		f.e.Config.CD.Command = filepath.Join(dir, "cdparanoia")
		// Called as: -q -d device [-Z] track file
		if err := writeScript(f.e.Config.CD.Command, "#!/bin/sh\nfor a; do track=$out; out=$a; done\n[ \"$track\" = 0 ] || exit 1\n"+script); err != nil {
			t.Fatal(err)
		}
		return judgeHidden(f.e.readTrack(t.Context(), "/dev/null", dir, 0), 2)
	}
	if h, warning := rip("exec ffmpeg -v error -y -f lavfi -i sine -t 2 -ar 44100 -ac 2 $out"); h == nil || h.Name != "track00.wav" || warning != "" {
		t.Error(h, warning)
	}
	os.Remove(dir + "/track00.wav")
	if h, warning := rip("exec ffmpeg -v error -y -f lavfi -i anullsrc=r=44100:cl=stereo -t 2 -fflags +bitexact $out"); h != nil || warning != "" {
		t.Error(h, warning)
	}
	if h, warning := rip("exit 1"); h != nil || !strings.Contains(warning, "hidden") {
		t.Error(h, warning)
	}

	// It gets the title from MusicBrainz, but not the album's from CD-Text.
	hidden := func(discID string, text *job.CDText) {
		t.Helper()
		j := f.cd(discID, text)
		b, err := os.ReadFile(abs(j, "track01.wav"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs(j, "track00.wav"), b, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := f.e.Store.Update(j.ID, func(j *job.Job) error {
			j.Files = append([]job.File{{Name: "track00.wav", Title: 0}}, j.Files...)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		f.want(f.work(), job.Done)
	}
	hidden("hidden", nil)
	f.exists("music/Duo/Secret/00 - Psst.flac")
	f.exists("music/Duo/Secret/01 - A.flac")
	hidden("none", &job.CDText{Artist: "Me", Title: "Mine", Titles: map[int]string{0: "Mine", 1: "One", 2: "Two"}})
	f.exists("music/Me/Mine/00 - Hidden Track.flac")
	f.exists("music/Me/Mine/02 - Two.flac")
	out, _ := exec.Command("metaflac", "--show-tag=TRACKNUMBER", "--show-tag=TRACKTOTAL", f.dir+"/music/Me/Mine/00 - Hidden Track.flac").Output()
	if strings.TrimSpace(string(out)) != "TRACKNUMBER=0\nTRACKTOTAL=2" {
		t.Errorf("%s", out)
	}
}

func TestFakePlaylists(t *testing.T) {
	f := setup(t)
	// Four playlists play the same scenes, and the last is the right one.
	f.disc("DUNE", 40, 40, 40, 40)
	script, err := os.ReadFile(f.e.Config.MakeMKV.Command)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Dir(strings.Fields(strings.SplitAfter(string(script), "cat ")[1])[0])
	info, _ := os.ReadFile(src + "/info")
	text := strings.Replace(string(info), "DVD disc", "Blu-ray disc", 1)
	for i, s := range []string{"1,2,3", "2,1,3", "3,2,1", "1,3,2"} {
		text += fmt.Sprintf("TINFO:%d,16,0,\"0010%[1]d.mpls\"\nTINFO:%[1]d,26,0,\"%s\"\n", i, s)
	}
	if err := os.WriteFile(src+"/info", []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	// Like MakeMKV, rip only the wanted title.
	fake := fmt.Sprintf(`#!/bin/sh
case "$*" in
*" info "*) cat %[1]s/info;;
*" mkv "*) for d; do n=$last; last=$d; done
	case $n in
	all) cp %[1]s/*.mkv "$d";;
	*) cp %[1]s/title_t0$n.mkv "$d";;
	esac;;
esac
`, src)
	if err := writeScript(f.e.Config.MakeMKV.Command, fake); err != nil {
		t.Fatal(err)
	}
	reply := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, reply) }))
	defer srv.Close()
	disc, err := f.e.MKV.Info(t.Context(), "dev:/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	check := func(want []int, why string) {
		t.Helper()
		right, reason := f.e.rightTitles(t.Context(), disc)
		if !slices.Equal(right, want) || !strings.Contains(reason, why) || (why == "") != (reason == "") {
			t.Error(right, reason)
		}
	}
	check(nil, "turned off")
	f.e.ID.Discs = &discdb.Client{URL: srv.URL}
	reply = `{"data":{"mediaItems":{"nodes":[]}}}`
	check(nil, "doesn't know")

	f.rip()
	jobs, _ := f.e.Store.List()
	j := jobs[len(jobs)-1]
	if len(j.Warnings) == 0 || !strings.Contains(j.Warnings[0], "4 playlists") || !strings.Contains(j.Warnings[0], "doesn't know") {
		t.Errorf("%q", j.Warnings)
	}
	if err := f.e.Store.Delete(j.ID); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(j.Dir) // the next job gets the same name

	title := func(n int, item string) string {
		return fmt.Sprintf(`{"duration":"0:40:00","size":1000,"sourceFile":"0010%d.mpls","item":%s}`, n, item)
	}
	reply = `{"data":{"mediaItems":{"nodes":[{"title":"Dune","year":1984,"type":"Movie","releases":[{"discs":[{"index":1,"titles":[` +
		title(0, "null") + "," + title(1, `{"title":"Decoy","type":"Other"}`) + "," + title(2, "null") + "," +
		title(3, `{"title":"Dune","type":"MainMovie"}`) + `]}]}]}]}}}`
	check([]int{3}, "")
	f.rip()
	jobs, _ = f.e.Store.List()
	j = jobs[len(jobs)-1]
	if len(j.Warnings) > 0 || len(j.Files) != 1 || j.Files[0].Title != 3 {
		t.Errorf("%q %v", j.Warnings, j.Files)
	}
}
