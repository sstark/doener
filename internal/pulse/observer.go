package pulse

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/kernlog"
	"github.com/sstark/doener/internal/makemkv"
	"github.com/sstark/doener/internal/spot"
)

// Step is what is known about a step of a rip beforehand.
type Step struct {
	What   string // e.g. ripping
	Total  int64
	Titles []makemkv.Title    // if they are saved directly from the disc
	Failed map[string][]int64 // offsets in files of the disc where an earlier attempt failed

	Bluray   bool
	DiscSize int64 // 0 if the drive isn't in use
}

// Observer draws the conclusions. It neither looks at files nor at the clock, so
// that a recorded rip can be replayed.
type Observer struct {
	Step
	Rip     job.Rip
	samples []job.Sample // of the last minutes
	logged  int          // percent
}

func NewObserver(s Step, now time.Time) *Observer {
	return &Observer{Step: s, Rip: job.Rip{Grown: now}, logged: -10}
}

var titleNumber = regexp.MustCompile(`t(\d+)\.mkv$`)

// See takes how much was saved in total, and the newest of the count files. It
// returns the progress, and whether that is worth a line in the log.
func (o *Observer) See(now time.Time, bytes int64, name string, size int64, count int) (text string, milestone bool) {
	if bytes == 0 || o.Total <= 0 {
		return "", false
	}
	s := job.Sample{At: now, Bytes: bytes}
	if len(o.samples) == 0 || bytes != o.samples[len(o.samples)-1].Bytes {
		if Stuck(&o.Rip, now) > 0 && len(o.samples) > 0 {
			o.Rip.BreakFrom, o.Rip.BreakTo = o.Rip.Grown, now
			o.samples = nil // the break says nothing about the speed from now on
		}
		o.Rip.Grown = now
	}
	o.samples = append(o.samples, s)
	if len(o.samples) > 24 {
		o.samples = o.samples[1:]
	}
	remember(&o.Rip, s)
	o.current(name, size, count)
	// Not everything on the disc is saved, so the total is a bit high.
	pct := int(min(99, bytes*100/o.Total))
	text = fmt.Sprintf("%s %d%%", o.What, pct)
	first := o.samples[0]
	if d := Stuck(&o.Rip, now); d > 0 {
		text += fmt.Sprintf(", stuck for %.0f min", d.Minutes())
	} else if t := now.Sub(first.At).Seconds(); t > 0 && bytes > first.Bytes && len(o.samples) > 5 { // the drive needs a moment to get going
		rate := float64(bytes-first.Bytes) / t
		left := time.Duration(max(0, float64(o.Total-bytes)) / rate * float64(time.Second))
		text += fmt.Sprintf(", %.0f MB/s, %.0f min left", rate/1e6, left.Minutes())
		if pct >= o.logged+10 {
			o.logged = pct / 10 * 10
			milestone = true
		}
	}
	return text, milestone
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

// current notes which title the file belongs to.
func (o *Observer) current(name string, size int64, count int) {
	i := slices.IndexFunc(o.Titles, func(t makemkv.Title) bool { return t.Output == name })
	if m := titleNumber.FindStringSubmatch(name); i < 0 && m != nil {
		n, _ := strconv.Atoi(m[1])
		i = slices.IndexFunc(o.Titles, func(t makemkv.Title) bool { return t.ID == n })
	}
	if i < 0 {
		return
	}
	t, r := o.Titles[i], &o.Rip
	r.File, r.Title, r.Number, r.Of = name, t.ID, count, len(o.Titles)
	r.FileBytes, r.FileTotal, r.FailedAt = size, t.Bytes, 0
	// The number of a segment is the name of the file with the video. If there are
	// several, the offset in the title isn't known.
	if n, err := strconv.Atoi(t.Segments); err == nil {
		for path, offsets := range o.Failed {
			if strings.EqualFold(filepath.Base(path), fmt.Sprintf("%05d.m2ts", n)) {
				r.FailedAt = slices.Max(offsets)
			}
		}
	}
}

// ReadErrors takes all read errors since the start, oldest first.
func (o *Observer) ReadErrors(found []kernlog.ReadError) {
	if len(found) == 0 {
		return
	}
	o.Rip.Errors, o.Rip.LastError = len(found), found[len(found)-1].At
	if o.DiscSize > 0 {
		var rings []spot.Ring
		for _, f := range found {
			rings = append(rings, spot.Video(o.Bluray, o.DiscSize, f.Pos))
		}
		o.Rip.Where = spot.Describe(rings)
	}
}
