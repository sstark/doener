package engine

import (
	"cmp"
	"context"
	"fmt"
	"image/jpeg"
	"log"
	"os"
	"path/filepath"
	"slices"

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
	if j.Kind != job.Video {
		return
	}
	if err := os.MkdirAll(filepath.Join(j.Dir, previewDir), 0o755); err != nil {
		log.Print(err)
		return
	}
	longest := slices.SortedFunc(slices.Values(j.Files), func(a, b job.File) int { return cmp.Compare(b.Seconds, a.Seconds) })
	for _, f := range longest[:min(len(longest), 10)] {
		path := TitlePreview(j, f.Title)
		if exists(path) {
			continue
		}
		frames, err := media.Frames(ctx, abs(j, f.Name), 5)
		if err != nil {
			log.Printf("%s: %v", j.ID, err)
			continue
		}
		if err := saveStrip(path, frames); err != nil {
			log.Printf("%s: preview: %v", j.ID, err)
		}
	}
	for i, c := range q.Choices {
		path := ChoicePreview(j, i+1)
		os.Remove(path) // of an earlier question
		if c.Image == "" {
			continue
		}
		img, err := e.images.Get(ctx, c.Image, nil)
		if err == nil {
			err = os.WriteFile(path, img, 0o644)
		}
		if err != nil {
			log.Printf("%s: poster: %v", j.ID, err)
		}
	}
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
