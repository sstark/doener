package replay

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sstark/doener/internal/acoustid"
	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/drive"
	"github.com/sstark/doener/internal/engine"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/record"
	"github.com/sstark/doener/internal/triage"
)

const (
	releaseID = "11111111-1111-1111-1111-111111111111"
	soundID   = "22222222-2222-2222-2222-222222222222"
)

// music knows no disc ID, but one album by the sound of its tracks.
func music(t *testing.T) *httptest.Server {
	release := `{"id":"` + releaseID + `","title":"Loud","date":"1999","artist-credit":[{"name":"Duo","artist":{"id":"a"}}],"release-group":{"id":"g"},
		"media":[{"position":1,"format":"CD","track-count":2,"tracks":[{"position":1,"title":"A","length":130667},{"position":2,"title":"B","length":133333}]}]}`
	mux := http.NewServeMux()
	mux.HandleFunc("/mb/discid/", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"releases":[]}`) })
	mux.HandleFunc("/mb/release", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("recording") == soundID {
			fmt.Fprintf(w, `{"releases":[%s]}`, release)
			return
		}
		fmt.Fprint(w, `{"releases":[]}`)
	})
	mux.HandleFunc("/mb/release/", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, release) })
	mux.HandleFunc("/cddb", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Query().Get("hello"), "me example.org") {
			t.Error("hello:", r.URL)
		}
		fmt.Fprint(w, "202 No match found\n")
	})
	mux.HandleFunc("/acoustid", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.FormValue("fingerprint"), "sound of track") {
			t.Error("fingerprint:", r.Form)
		}
		fmt.Fprintf(w, `{"status":"ok","results":[{"score":0.95,"recordings":[{"id":%q}]}]}`, soundID)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// ripped has a recorded CD identified by its sound.
func ripped(t *testing.T) (*fixture, *httptest.Server, string) {
	srv := music(t)
	f := setup(t, func(c *config.Config) {
		c.MusicBrainz.URL, c.MusicBrainz.CoverArtURL, c.AcoustID.URL = srv.URL+"/mb", srv.URL+"/caa", srv.URL+"/acoustid"
		c.GnuDB.URL, c.GnuDB.Email = srv.URL+"/cddb", "me@example.org"
	})
	f.e.ID.AcoustID.Fingerprint = func(ctx context.Context, path string) (acoustid.Fingerprint, error) {
		// as the real one does
		fp := acoustid.Fingerprint{Duration: 131, Fingerprint: "sound of " + filepath.Base(path)}
		record.From(ctx).Add(record.Evidence, map[string]any{"file": filepath.Base(path), "sound": fp})
		return fp, nil
	}
	raw := engine.RawCD{Entries: []drive.Track{{Number: 1, LBA: 200}, {Number: 2, LBA: 10000}}, Leadout: 20000}
	cd, err := raw.Parse()
	if err != nil {
		t.Fatal(err)
	}
	read := []engine.ReadTrack{{Track: 1, Name: "track01.wav"}, {Track: 2, Name: "track02.wav", Warning: "track 2 was hard to read"},
		{Track: 0, Name: "track00.wav", Peak: 5000}}
	result := cd.Judge(read)
	j := &job.Job{Kind: job.Music, State: job.Ripped, TOC: cd.TOC, Files: result.Files, Warnings: result.Warnings}
	if err := f.e.Store.Create(j, f.c.StagingDir); err != nil {
		t.Fatal(err)
	}
	_, s := f.e.Records.Open(t.Context(), j.ID)
	s.Add(record.Disc, engine.CDRecord{Raw: &raw, CD: cd})
	for _, r := range read {
		s.Add(record.CD, engine.CDEvent{Read: &r})
	}
	s.Add(record.CD, engine.CDEvent{Result: &result})
	s.Close()
	if err := f.e.Process(t.Context()); err != nil {
		t.Fatal(err)
	}
	return f, srv, j.ID
}

func TestCD(t *testing.T) {
	f, srv, id := ripped(t)
	srv.Close()
	x := triage.Expected{Problem: triage.Title, Type: "music", Release: releaseID}
	r := f.report(id, x, false, nil)
	f.replay(r, Options{}, nil, "2 tracks, disc ID", "3 seconds before track 1", "3 tracks, one of them hidden", "track 2 was hard to read",
		"Duo - Loud (AcoustID)", "expected:  right")
	var out bytes.Buffer
	if err := Run(t.Context(), r, &out, Options{}); err != nil || strings.Count(out.String(), "now:       the same") != 3 {
		t.Error(err, out.String())
	}
	for name, b := range r.files {
		if bytes.Contains(b, []byte("example.org")) {
			t.Error("the e-mail address is in", name)
		}
	}
	x.Release = "33333333-3333-3333-3333-333333333333"
	f.replay(f.report(id, x, false, nil), Options{}, ErrWrong)
}

// If the disc is understood in another way than before, it has another disc ID.
func TestCDFixed(t *testing.T) {
	f, _, id := ripped(t)
	r := f.report(id, triage.Expected{}, false, nil)
	disc := r.files[record.Disc]
	r.files[record.Disc] = bytes.Replace(disc, []byte(`"lba":10000`), []byte(`"lba":10001`), 1)
	if bytes.Equal(disc, r.files[record.Disc]) {
		t.Fatal("nothing changed")
	}
	f.replay(r, Options{}, ErrIncomplete, "DIFFERENT: 2 tracks, disc ID", "NOT IN THE RECORDING", "/mb/discid/")
}

func TestSoundMissing(t *testing.T) {
	f, _, id := ripped(t)
	r := f.report(id, triage.Expected{}, false, func(dir string) {
		if err := os.Remove(dir + "/" + record.Evidence); err != nil {
			t.Fatal(err)
		}
	})
	f.replay(r, Options{}, ErrIncomplete, "NOT IN THE RECORDING: the sound of track01.wav")
}

// Nonsense in a report must not crash.
func TestStrangeCD(t *testing.T) {
	f := setup(t, nil)
	for _, disc := range []string{`{"raw_cd":{}}`, `{"raw_cd":{"entries":[{"number":1,"lba":0}],"leadout":100},"toc":{"disc_id":"x"}}`,
		`{"raw_cd":{"entries":[{"number":1,"data":true}]},"error":"no audio tracks"}`} {
		r := &Report{map[string][]byte{"job.json": []byte("{}"), record.Disc: []byte(disc + "\n"),
			record.CD: []byte(`{"read":{"track":77}}` + "\n" + `{"read":{"track":-1}}` + "\n" + `{"result":{}}` + "\n")}}
		f.replay(r, Options{}, nil, "Audio CD")
	}
}
