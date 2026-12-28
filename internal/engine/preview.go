package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/sstark/doener/internal/httpx"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/media"
	"github.com/sstark/doener/internal/termimg"
)

const previewDir = "preview"

// TitlePreview and ChoicePreview are where the pictures for a question are.
func TitlePreview(j *job.Job, title int) string {
	return filepath.Join(j.Dir, previewDir, fmt.Sprintf("title%02d.jpg", title))
}

func ChoicePreview(j *job.Job, choice int) string {
	return filepath.Join(j.Dir, previewDir, fmt.Sprintf("choice%02d.jpg", choice))
}

// preview prepares pictures for a question, so that they are there when the
// user gets around to answering. They are optional.
func (e *Engine) preview(ctx context.Context, j *job.Job, q *job.Question) {
	if err := os.MkdirAll(filepath.Join(j.Dir, previewDir), 0o755); err != nil {
		log.Print(err)
		return
	}
	if j.Kind == job.Video {
		strips(ctx, j)
	}
	e.choicePreviews(ctx, j, q)
}

// strips saves some frames of the longest titles, except those that are only a
// still picture with audio.
func strips(ctx context.Context, j *job.Job) {
	longest := slices.SortedFunc(slices.Values(j.Files), func(a, b job.File) int { return cmp.Compare(b.Seconds, a.Seconds) })
	n := 0
	for _, f := range longest {
		if n == 10 || ctx.Err() != nil {
			break
		}
		path := TitlePreview(j, f.Title)
		if exists(path) {
			n++
			continue
		}
		if info, err := media.Probe(ctx, abs(j, f.Name)); err == nil && info.Still() {
			continue
		}
		n++
		frames, err := media.Frames(ctx, abs(j, f.Name), 5)
		if err != nil {
			log.Printf("%s: %v", j.ID, err)
			continue
		}
		if err := saveStrip(path, frames); err != nil {
			log.Printf("%s: preview: %v", j.ID, err)
		}
	}
}

// choicePreviews downloads the posters or covers of the choices. The question
// waits for them, but not for long.
func (e *Engine) choicePreviews(ctx context.Context, j *job.Job, q *job.Question) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	slots := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i, c := range q.Choices {
		path := ChoicePreview(j, i+1)
		os.Remove(path) // of an earlier question
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			for _, url := range []string{c.Image, c.AltImage} {
				if url == "" {
					continue
				}
				img, err := e.images.Get(ctx, url, nil)
				if err == nil {
					err = os.WriteFile(path, img, 0o644)
				}
				if err == nil {
					return
				}
				if !errors.Is(err, httpx.ErrNotFound) { // many albums have no cover
					log.Printf("%s: picture of choice %d: %v", j.ID, i+1, err)
				}
			}
		})
	}
	wg.Wait()
}

func saveStrip(path string, frames [][]byte) error {
	img, err := termimg.Join(frames)
	if err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return jpeg.Encode(f, img, &jpeg.Options{Quality: 80})
}
