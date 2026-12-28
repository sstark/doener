package engine

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/kernlog"
	"github.com/sstark/doener/internal/makemkv"
	"github.com/sstark/doener/internal/pulse"
	"github.com/sstark/doener/internal/spot"
)

// watched is a step of a rip whose progress is followed.
type watched struct {
	id, what string
	dir      string // it grows towards total
	total    int64
	titles   []makemkv.Title    // if they are saved directly from the disc
	failed   map[string][]int64 // offsets in files of the disc where an earlier attempt failed

	// The drive, if it is in use
	dev      string
	bluray   bool
	discSize int64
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
		var samples []job.Sample // of the last minutes
		rip := job.Rip{Grown: started}
		logged := -10
		kernel := w.dev != "" && kernlog.Available(ctx)
		asked := started
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			now := time.Now()
			if kernel && now.Sub(asked) >= time.Minute {
				asked = now
				e.kernelErrors(ctx, w, started, &rip)
			}
			if !kernel {
				mu.Lock()
				rip.Errors, rip.LastError = told, last
				mu.Unlock()
			}
			s := job.Sample{At: now, Bytes: dirSize(w.dir)}
			if s.Bytes == 0 || w.total <= 0 {
				continue
			}
			if len(samples) == 0 || s.Bytes != samples[len(samples)-1].Bytes {
				rip.Grown = now
			}
			samples = append(samples, s)
			if len(samples) > 24 {
				samples = samples[1:]
			}
			remember(&rip, s)
			w.current(&rip)
			// Not everything on the disc is saved, so the total is a bit high.
			pct := int(min(99, s.Bytes*100/w.total))
			text := fmt.Sprintf("%s %d%%", w.what, pct)
			if d := pulse.Stuck(&rip, now); d > 0 {
				text += fmt.Sprintf(", stuck for %.0f min", d.Minutes())
			} else if t := s.At.Sub(samples[0].At).Seconds(); t > 0 && s.Bytes > samples[0].Bytes {
				rate := float64(s.Bytes-samples[0].Bytes) / t
				left := time.Duration(max(0, float64(w.total-s.Bytes)) / rate * float64(time.Second))
				if len(samples) > 5 { // the drive needs a moment to get going
					text += fmt.Sprintf(", %.0f MB/s, %.0f min left", rate/1e6, left.Minutes())
				}
				if len(samples) > 5 && pct >= logged+10 {
					logged = pct / 10 * 10
					log.Printf("%s: %s", w.id, text)
				}
			}
			state := rip
			state.History = slices.Clone(rip.History)
			e.update(w.id, func(j *job.Job) { j.Progress, j.Rip = text, &state })
		}
	}()
	return &client, func() { cancel(); <-done }
}

// remember keeps one sample per minute, and the current one as the last.
func remember(r *job.Rip, s job.Sample) {
	const most = 60
	if n := len(r.History); n >= 2 && s.At.Sub(r.History[n-2].At) < time.Minute {
		r.History[n-1] = s
		return
	}
	r.History = append(r.History, s)
	if len(r.History) > most {
		r.History = r.History[1:]
	}
}

// current finds the title that is being saved.
func (w *watched) current(r *job.Rip) {
	if len(w.titles) == 0 {
		return
	}
	var newest os.FileInfo
	paths := videos(w.dir)
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && (newest == nil || info.ModTime().After(newest.ModTime())) {
			newest = info
		}
	}
	if newest == nil {
		return
	}
	name := newest.Name()
	i := slices.IndexFunc(w.titles, func(t makemkv.Title) bool { return t.Output == name })
	if m := titleNumber.FindStringSubmatch(name); i < 0 && m != nil {
		n, _ := strconv.Atoi(m[1])
		i = slices.IndexFunc(w.titles, func(t makemkv.Title) bool { return t.ID == n })
	}
	if i < 0 {
		return
	}
	t := w.titles[i]
	r.File, r.Title, r.Number, r.Of = name, t.ID, len(paths), len(w.titles)
	r.FileBytes, r.FileTotal, r.FailedAt = newest.Size(), t.Bytes, 0
	// The number of a segment is the name of the file with the video. If there are
	// several, the offset in the title isn't known.
	if n, err := strconv.Atoi(t.Segments); err == nil {
		for path, offsets := range w.failed {
			if strings.EqualFold(filepath.Base(path), fmt.Sprintf("%05d.m2ts", n)) {
				r.FailedAt = slices.Max(offsets)
			}
		}
	}
}

// kernelErrors asks the kernel for read errors, and where they are.
func (e *Engine) kernelErrors(ctx context.Context, w watched, since time.Time, r *job.Rip) {
	found, err := kernlog.ReadErrors(ctx, w.dev, since)
	if err != nil || len(found) == 0 {
		return
	}
	r.Errors = len(found)
	r.LastError = slices.MaxFunc(found, func(a, b kernlog.ReadError) int { return cmp.Compare(a.At.UnixNano(), b.At.UnixNano()) }).At
	if w.discSize > 0 {
		var rings []spot.Ring
		for _, f := range found {
			rings = append(rings, spot.Video(w.bluray, w.discSize, f.Pos))
		}
		r.Where = spot.Describe(rings)
	}
}
