package engine

import (
	"os"
	"strings"
	"testing"

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/record"
)

func TestRecording(t *testing.T) {
	f := setup(t)
	f.disc("DUNE", 40, 52)
	f.rip()
	j := f.work()
	f.want(j, job.NeedsInput)
	dir := record.Dir(f.e.Config.StateDir, j.ID)
	for name, text := range map[string]string{
		record.MakeMKV:  `CINFO:32,0,"DUNE"`,
		record.Disc:     `"copy_first":false`,
		record.Pulse:    `"step"`,
		record.Probe:    `"codec_type":"video"`,
		record.Identify: `"state":"ripped"`,
	} {
		if b, err := os.ReadFile(dir + "/" + name); err != nil || !strings.Contains(string(b), text) {
			t.Errorf("%s: %v\n%s", name, err, b)
		}
	}
	if b, _ := os.ReadFile(dir + "/" + record.MakeMKV); strings.Contains(string(b), "PRGV") {
		t.Error("progress was recorded")
	}
	if _, err := os.Stat(dir + "/" + record.HTTP); err != nil {
		t.Error(err)
	}

	// The same disc is not ripped again, and leaves nothing.
	f.rip()
	if all, _ := os.ReadDir(f.e.Config.StateDir + "/records"); len(all) != 1 {
		t.Error(all)
	}
}

func TestRecordingOff(t *testing.T) {
	f := setup(t)
	f.e.Records = nil
	f.disc("DUNE", 40)
	f.rip()
	f.want(f.work(), job.Done)
	if exists(f.e.Config.StateDir + "/records") {
		t.Error("something was recorded")
	}
}

func TestRelated(t *testing.T) {
	show := func(id string, tmdb int, title string) *job.Job {
		return &job.Job{ID: id, Identity: &job.Identity{TMDBID: tmdb, Title: title}, Log: []string{"x"}}
	}
	jobs := []*job.Job{show("same", 7, "The Knick"), show("other", 8, "Private"), show("possible", 9, "The Nick"), show("self", 7, "The Knick"),
		show("manual", 0, "Home Video"), {ID: "new"}}
	ids := func(out []*job.Job) (s string) {
		for _, j := range out {
			s += j.ID + " "
		}
		return s
	}
	self := jobs[3]
	if got := ids(related(self, self.Identity, nil, jobs)); got != "same " {
		t.Error(got)
	}
	q := &job.Question{Choices: []job.Choice{{Decision: job.Decision{TMDBID: 9}}, {}}}
	if got := ids(related(self, nil, q, jobs)); got != "possible " {
		t.Error(got)
	}
	album := func(id, artist, title string) *job.Job {
		return &job.Job{ID: id, Identity: &job.Identity{Title: title, Album: &job.AlbumIdentity{Artist: artist}}}
	}
	albums := []*job.Job{album("one", "Jürgen", "MINE"), album("private", "Jürgen", "Yours"), album("two", "Juergen read by Me", "Mine")}
	if got := ids(related(albums[2], albums[2].Identity, nil, albums)); got != "one " {
		t.Error(got)
	}
	q = &job.Question{Choices: []job.Choice{{Decision: job.Decision{Tracks: &job.CDText{Artist: "Juergen", Title: "Mine (Disc 1)"}}}}}
	if got := ids(related(albums[2], nil, q, albums)); got != "one " {
		t.Error(got)
	}
	if len(jobs[0].Log) != 1 {
		t.Error("the job itself was changed")
	}
}
