package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sstark/doener/internal/golden"
	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
)

// What status and show print about jobs in all kinds of states.
func TestOutput(t *testing.T) {
	local := time.Local
	time.Local = time.UTC
	defer func() { time.Local = local }()
	now := time.Date(2026, 12, 28, 2, 0, 0, 0, time.UTC)
	ago := func(minutes int) time.Time { return now.Add(-time.Duration(minutes) * time.Minute) }
	saved := func(perMinute ...int64) (h []job.Sample) {
		sum := int64(0)
		for i, mb := range perMinute {
			sum += mb * 1e6
			h = append(h, job.Sample{At: ago(len(perMinute) - 1 - i), Bytes: sum})
		}
		return h
	}
	knick := &job.Identity{Type: "tv", Title: "The Knick", Year: 2014, TMDBID: 7, Season: 1, Source: "disc order",
		Items: map[int]job.Item{0: {Role: job.RoleEpisode, Episodes: []int{1}}, 2: {Role: job.RoleExtra}}}
	jobs := []*job.Job{
		{Label: "FINE", State: job.Ripping, Progress: "ripping 12%, 25 MB/s, 20 min left", Rip: &job.Rip{Grown: now,
			History: saved(500, 500, 500, 500), File: "x_t00.mkv", Number: 1, Of: 1, FileBytes: 2e9, FileTotal: 16e9}},
		{Label: "STUCK", State: job.Ripping, Progress: "ripping 8%, stuck for 11 min", Rip: &job.Rip{Grown: ago(11),
			History: saved(500, 500, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0), File: "x_t01.mkv", Title: 1, Number: 1, Of: 2,
			FileBytes: 1e9, FileTotal: 12.5e9, Errors: 40, LastError: ago(1), Where: "look for dirt or scratches 12–15 mm from the outer edge"}},
		{Label: "AGAIN", State: job.Ripping, Progress: "ripping 11%, 5 MB/s, 79 min left", Rip: &job.Rip{Grown: now, BreakFrom: ago(7), BreakTo: ago(2),
			History: saved(500, 500, 500, 0, 0, 0, 0, 500, 500, 500), File: "x_t01.mkv", Title: 1, Number: 1, Of: 2,
			FileBytes: 3e9, FileTotal: 12.5e9, FailedAt: 1.4e9, Errors: 1, LastError: ago(4)}},
		{Label: "KNICK_D1", State: job.Prepared, Identity: knick, Files: []job.File{
			{Name: "x_t00.mkv", Title: 0, Seconds: 3480}, {Name: "x_t02.mkv", Title: 2, Seconds: 240}}},
		{Label: "KNICK_D2", State: job.Prepared, Identity: knick, Warnings: []string{job.MissingWarning(1, 3480)}},
		{Label: "QUESTION", State: job.NeedsInput, Question: &job.Question{Text: "Which movie is it?\nThe label is QUESTION.",
			Choices: []job.Choice{{Label: "Dune (1984)"}, {Label: "Dune (2021)"}}}},
		{Label: "LATER", State: job.Ready, Error: "TMDB can't be reached", RetryAt: now.Add(10 * time.Minute)},
		{Label: "BROKEN", State: job.Failed, Error: "nothing could be ripped", Log: []string{"2026-12-28 01:00:00 29 titles, 44.8 GB"}},
		{Label: "OLD", State: job.Done},
	}
	dir := t.TempDir()
	store, err := job.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	a := &app{store: store, out: &out, now: func() time.Time { return now }}
	for i, j := range jobs {
		// Not with store.Create, whose ID depends on the time.
		j.ID, j.Created = fmt.Sprintf("261228-01%02d", i), now.Add(time.Duration(i)*time.Second)
		j.Dir, j.Kind, j.DiscType = "/staging/"+j.ID, job.Video, "Blu-ray disc"
		b, err := json.Marshal(j)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "jobs", j.ID+".json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		a.show(j)
		golden.Check(t, filepath.Join("testdata", "output", "show-"+j.Label+".txt"), out.String())
	}
	out.Reset()
	if err := a.status(false); err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "testdata/output/status.txt", out.String())
	out.Reset()
	a.printChecks(jobs[3], []identify.Check{
		{Title: 0, Episodes: []int{1}, Result: identify.Confirmed, Why: []string{"dialogue", "credits (3 guest stars)"}},
		{Title: 1, Episodes: []int{2}, Result: identify.Contradicted, Looks: 3, Why: []string{"credits (director, 2 guest stars)"}},
		{Title: 3, Episodes: []int{3, 4}, Result: identify.Unclear, Why: []string{"no subtitles", "no telling names in the credits"}},
		{Title: 4, Episodes: []int{5}, Result: identify.Lost, Why: []string{"could not be ripped"}},
		{Title: 5, Result: identify.Lost, Why: []string{"could not be ripped", "nobody knows which episode it is"}},
	})
	golden.Check(t, "testdata/output/check-episodes.txt", out.String())
}
