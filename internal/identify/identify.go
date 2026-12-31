// Package identify finds out what is on a disc. It never waits for the user:
// when in doubt it returns a question, and runs again once that is answered.
package identify

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"time"

	"github.com/sstark/doener/internal/acoustid"
	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/discdb"
	"github.com/sstark/doener/internal/gnudb"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/llm"
	"github.com/sstark/doener/internal/media"
	"github.com/sstark/doener/internal/musicbrainz"
	"github.com/sstark/doener/internal/record"
	"github.com/sstark/doener/internal/tmdb"
	"github.com/sstark/doener/internal/wikidata"
)

type Identifier struct {
	Config   *config.Config
	Store    *job.Store
	TMDB     *tmdb.Client
	MB       *musicbrainz.Client
	GnuDB    *gnudb.Client    // nil = disabled
	AcoustID *acoustid.Client // nil = disabled
	Discs    *discdb.Client   // nil = disabled
	Cuts     *wikidata.Client // nil = disabled
	AI       *llm.Client      // nil = disabled
	// Evidence replaces the look into the files, for a replay without them.
	Evidence func(ctx context.Context, name string) (dialogue string, pictures [][]byte)
}

// New sets up the services that are configured.
func New(c *config.Config, s *job.Store) (*Identifier, error) {
	key, err := c.TMDB.Key()
	if err != nil {
		return nil, err
	}
	x := &Identifier{
		Config: c, Store: s,
		TMDB:  tmdb.New(c.TMDB.URL, key, c.TMDB.Language),
		MB:    musicbrainz.New(c.MusicBrainz.URL, c.MusicBrainz.CoverArtURL),
		GnuDB: gnudb.New(c.GnuDB.URL, c.GnuDB.Email),
	}
	if c.AcoustID.URL != "" {
		key, err := c.AcoustID.Key()
		if err != nil {
			return nil, err
		}
		x.AcoustID = &acoustid.Client{URL: c.AcoustID.URL, UserKey: key}
	}
	if c.Identify.TheDiscDB != "" {
		x.Discs = &discdb.Client{URL: c.Identify.TheDiscDB}
	}
	if c.Identify.Wikidata != "" {
		x.Cuts = wikidata.New(c.Identify.Wikidata)
	}
	if c.AI.Enabled {
		x.AI = &llm.Client{URL: c.AI.URL, Model: c.AI.Model}
	}
	return x, nil
}

// Identify returns an identity or a question; both if the work is known and
// only details such as versions or languages are open. Errors are temporary
// problems such as a missing network connection.
func (x *Identifier) Identify(ctx context.Context, j *job.Job) (*job.Identity, *job.Question, error) {
	if j.Kind == job.Music {
		return x.music(ctx, j)
	}
	id, q, err := x.video(ctx, j)
	if q == nil && err == nil {
		x.earlierLanguages(j, id)
		x.cuts(ctx, j, id)
		if q = x.askPart(j, id); q != nil {
			return id, q, nil
		}
		q = followUp(j, id, x.Config.Languages)
	}
	return id, q, err
}

func ask(kind, text string, choices ...job.Choice) *job.Question {
	return &job.Question{Kind: kind, Text: text, Choices: choices, Asked: time.Now()}
}

// lines is how many subtitles of a title the AI gets to read.
const lines = 120

// evidence collects what the AI can judge a title by: dialogue if there are
// subtitles, otherwise pictures. Both may be empty.
func (x *Identifier) evidence(ctx context.Context, j *job.Job, name string) (dialogue string, pictures [][]byte) {
	if x.Evidence != nil {
		return x.Evidence(ctx, name)
	}
	defer func() {
		record.From(ctx).Add(record.Evidence, map[string]any{"file": name, "characters": len(dialogue), "pictures": len(pictures),
			"private": map[string]string{"dialogue": dialogue}})
	}()
	path := filepath.Join(j.Dir, name)
	text, err := x.dialogue(ctx, path, j.Dir)
	if err == nil && text != "" {
		return text, nil
	}
	if err != nil && !errors.Is(err, media.ErrNoSubtitles) && ctx.Err() == nil {
		log.Printf("%s: can't read the subtitles of %s: %v", j.ID, name, err)
	}
	pictures, err = media.Frames(ctx, path, x.Config.AI.Frames)
	if err != nil && ctx.Err() == nil {
		log.Printf("%s: %v", j.ID, err)
	}
	return "", pictures
}

// dialogue returns a sample of the subtitles, or "" if there is too little.
// Temporary files go to tmp.
func (x *Identifier) dialogue(ctx context.Context, path, tmp string) (string, error) {
	text, sheets, err := media.Subtitles(ctx, path, x.Config.TMDB.Language, tmp, lines)
	if err == nil && len(sheets) > 0 {
		text, err = x.AI.Read(ctx, sheets)
	}
	if err != nil || len(text) <= 200 {
		return "", err
	}
	return text, nil
}

// choose asks the AI. A broken AI must not stop anything.
func (x *Identifier) choose(ctx context.Context, task string, options []string, images [][]byte) llm.Verdict {
	v, err := x.AI.Choose(ctx, task, options, images)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("AI is not available: %v", err)
		}
		return llm.Verdict{Choice: -1}
	}
	return v
}

func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
