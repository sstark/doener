package engine

import (
	"context"
	"log"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/kernlog"
	"github.com/sstark/doener/internal/makemkv"
	"github.com/sstark/doener/internal/pulse"
	"github.com/sstark/doener/internal/record"
)

// watched is a step of a rip whose progress is followed.
type watched struct {
	pulse.Step
	id, dir string // dir grows towards Total
	dev     string // the drive, if it is in use
	rec     *record.Session
}

// follow reports how far the step is, until stop is called. MakeMKV's own numbers
// start over with every step, and repeat for steps that save nothing. mkv has
// to be used for the step, so that its read errors are noticed.
func (e *Engine) follow(w watched) (mkv *makemkv.Client, stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	started := time.Now()

	var mu sync.Mutex
	var told int // read errors that MakeMKV told about
	var last time.Time
	client := *e.MKV
	client.Problem = func(text string) {
		if len(makemkv.Damage([]string{text})) > 0 {
			mu.Lock()
			defer mu.Unlock()
			told, last = told+1, time.Now()
		}
	}

	go func() {
		defer close(done)
		o := pulse.NewObserver(w.Step, started)
		kernel := w.dev != "" && kernlog.Available(ctx)
		asked := started
		w.rec.Add(record.Pulse, map[string]any{"step": w.Step, "kernel": kernel})
		var before int64
		errors := 0
		for {
			select {
			case <-ctx.Done():
				w.rec.Add(record.Pulse, map[string]any{"end": true})
				return
			case <-time.After(5 * time.Second):
			}
			now := time.Now()
			if kernel && now.Sub(asked) >= time.Minute {
				asked = now
				if found, err := kernlog.ReadErrors(ctx, w.dev, started); err == nil {
					o.ReadErrors(found)
					if len(found) != errors {
						errors = len(found)
						w.rec.Add(record.Pulse, map[string]any{"read_errors": found})
					}
				}
			}
			if !kernel {
				mu.Lock()
				o.Rip.Errors, o.Rip.LastError = told, last
				mu.Unlock()
				if o.Rip.Errors != errors {
					errors = o.Rip.Errors
					w.rec.Add(record.Pulse, map[string]any{"errors": errors, "last": o.Rip.LastError})
				}
			}
			name, size, count := newest(w.dir)
			total := dirSize(w.dir)
			if total != before {
				before = total
				w.rec.Add(record.Pulse, map[string]any{"total": total, "file": name, "size": size, "count": count})
			}
			text, milestone := o.See(now, total, name, size, count)
			if text == "" {
				continue
			}
			if milestone {
				log.Printf("%s: %s", w.id, text)
			}
			state := o.Rip
			state.History = slices.Clone(state.History)
			e.update(w.id, func(j *job.Job) { j.Progress, j.Rip = text, &state })
		}
	}()
	return &client, func() { cancel(); <-done }
}

// newest returns the video that is being saved, and how many there are.
func newest(dir string) (name string, size int64, count int) {
	var last time.Time
	paths := videos(dir)
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && (name == "" || info.ModTime().After(last)) {
			name, size, last = info.Name(), info.Size(), info.ModTime()
		}
	}
	return name, size, len(paths)
}
