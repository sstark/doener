// Package pulse says how a rip is going, from what was seen in the last minutes.
package pulse

import (
	"fmt"
	"time"

	"github.com/sstark/doener/internal/job"
)

const (
	// Files grow in steps, so a short break means nothing.
	stuck = 2 * time.Minute
	// How long a hiccup is worth mentioning when it is over.
	recent = 30 * time.Minute
)

// Stuck returns for how long nothing was saved, or 0 if that is normal.
func Stuck(r *job.Rip, now time.Time) time.Duration {
	if d := now.Sub(r.Grown); !r.Grown.IsZero() && d >= stuck {
		return d
	}
	return 0
}

// Summary describes the rip, one line per topic.
func Summary(r *job.Rip, now time.Time) (lines []string) {
	if r.File != "" && r.Of > 0 {
		size := gb(r.FileBytes)
		if r.FileTotal > 0 {
			size += " of about " + gb(r.FileTotal)
		}
		lines = append(lines, fmt.Sprintf("title %d (%d of %d): %s", r.Title, r.Number, r.Of, size))
	}
	if unusual := Unusual(r, now); len(unusual) > 0 {
		return append(lines, unusual...)
	}
	return append(lines, "nothing unusual")
}

// Unusual returns only what deserves attention, or nothing.
func Unusual(r *job.Rip, now time.Time) (lines []string) {
	add := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	clock := func(t time.Time) string { return t.Local().Format("15:04") }
	d := Stuck(r, now)
	switch {
	case d > 0:
		add("stuck for %s, since %s; MakeMKV keeps trying", minutes(d), clock(r.Grown))
	default:
		if from, to := lastBreak(r.History); !to.IsZero() && now.Sub(to) < recent {
			add("was stuck for %s, going on since %s", minutes(to.Sub(from)), clock(to))
		}
		if speed, best := speeds(r.History); best > 0 && speed < best/3 {
			add("slow: %.0f MB/s, it was %.0f before", speed/1e6, best/1e6)
		}
	}
	if r.FailedAt > 0 {
		if r.FileBytes > r.FailedAt {
			add("past the place where it failed before (%s)", gb(r.FailedAt))
		} else {
			add("it failed before at %s of this title", gb(r.FailedAt))
		}
	}
	if r.Errors > 0 {
		text := fmt.Sprintf("%d read errors, the last one at %s", r.Errors, clock(r.LastError))
		if r.Errors == 1 {
			text = "a read error at " + clock(r.LastError)
		}
		if r.Where != "" {
			text += "; " + r.Where
		}
		add("%s", text)
	}
	return lines
}

func gb(n int64) string { return fmt.Sprintf("%.1f GB", float64(n)/1e9) }

func minutes(d time.Duration) string {
	n := int(d.Round(time.Minute).Minutes())
	if n == 1 {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", n)
}

// lastBreak finds the last time that nothing was saved for a while.
func lastBreak(h []job.Sample) (from, to time.Time) {
	start := 0
	for i := 1; i < len(h); i++ {
		if h[i].Bytes == h[start].Bytes {
			continue
		}
		// The previous sample is the last one without growth.
		if h[i-1].At.Sub(h[start].At) >= stuck {
			from, to = h[start].At, h[i].At
		}
		start = i
	}
	return from, to
}

// speeds returns that of the last minutes and the best before, in bytes per second.
func speeds(h []job.Sample) (now, best float64) {
	const span = 3 // samples, because of the steps
	rate := func(i int) float64 {
		return float64(h[i].Bytes-h[i-span].Bytes) / max(1, h[i].At.Sub(h[i-span].At).Seconds())
	}
	if len(h) < 3*span { // too early to say
		return 0, 0
	}
	last := len(h) - 1
	for i := span; i <= last-span; i++ {
		best = max(best, rate(i))
	}
	return rate(last), best
}
