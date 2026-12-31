package engine

import (
	"context"
	"encoding/json"
	"log"

	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/record"
)

// recordIdentify keeps the job as it is now, because later steps change it. The
// returned function adds what came out, and the other jobs that may have had an
// influence on it.
func (e *Engine) recordIdentify(ctx context.Context, j *job.Job) func(*job.Identity, *job.Question, error) {
	rec := record.From(ctx)
	if rec == nil {
		return func(*job.Identity, *job.Question, error) {}
	}
	before, err := json.Marshal(j)
	if err != nil {
		log.Print(err)
	}
	jobs, err := e.Store.List()
	if err != nil {
		log.Print(err)
	}
	return func(id *job.Identity, q *job.Question, err error) {
		entry := map[string]any{"job": json.RawMessage(before), "related": related(j, id, q, jobs), "identity": id, "question": q}
		if err != nil {
			entry["error"] = err.Error()
		}
		rec.Add(record.Identify, entry)
	}
}

// related returns the other jobs with the same work, or one that is a possible
// answer. The rest of the collection is not needed, and private.
func related(j *job.Job, id *job.Identity, q *job.Question, jobs []*job.Job) (out []*job.Job) {
	works, albums, titles, names := map[int]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	if id != nil {
		works[id.TMDBID], titles[id.Title] = true, true
		if id.Album != nil {
			albums[id.Album.ReleaseID], albums[id.Album.GroupID] = true, true
			names[identify.AlbumName(id.Album.Artist, id.Title)] = true
		}
	}
	if q != nil {
		for _, c := range q.Choices {
			works[c.Decision.TMDBID], albums[c.Decision.ReleaseID] = true, true
			if t := c.Decision.Tracks; t != nil { // the question may be which disc of it this is
				names[identify.AlbumName(t.Artist, t.Title)] = true
			}
		}
	}
	for _, o := range jobs {
		i := o.Identity
		if o.ID == j.ID || i == nil {
			continue
		}
		if i.TMDBID != 0 && works[i.TMDBID] || i.Title != "" && titles[i.Title] ||
			i.Album != nil && (names[identify.AlbumName(i.Album.Artist, i.Title)] || i.Album.ReleaseID != "" && albums[i.Album.ReleaseID] || i.Album.GroupID != "" && albums[i.Album.GroupID]) {
			short := *o
			short.Log = nil
			out = append(out, &short)
		}
	}
	return out
}
