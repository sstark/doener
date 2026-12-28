package pulse

import (
	"strings"
	"testing"
	"time"

	"github.com/sstark/doener/internal/job"
)

func TestSummary(t *testing.T) {
	start := time.Date(2026, 12, 28, 1, 0, 0, 0, time.Local)
	// saved builds a history from MB per minute.
	saved := func(perMinute ...int64) *job.Rip {
		r := &job.Rip{Grown: start, History: []job.Sample{{At: start, Bytes: 1}}}
		for i, mb := range perMinute {
			at, before := start.Add(time.Duration(i+1)*time.Minute), r.History[i].Bytes
			r.History = append(r.History, job.Sample{At: at, Bytes: before + mb*1e6})
			if mb > 0 {
				if Stuck(r, at) > 0 {
					r.BreakFrom, r.BreakTo = r.Grown, at
				}
				r.Grown = at
			}
		}
		return r
	}
	for name, c := range map[string]struct {
		rip  *job.Rip
		more func(*job.Rip)
		want string
	}{
		"fine":        {saved(500, 600, 500, 600, 500, 600, 500, 600, 500, 600), nil, "nothing unusual"},
		"just begun":  {saved(500), nil, "nothing unusual"},
		"short break": {saved(500, 500, 500), func(r *job.Rip) { r.Grown = r.Grown.Add(-90 * time.Second) }, "nothing unusual"},
		"two minutes": {saved(500, 500, 0, 500, 500), nil, "was stuck for 2 minutes, going on since 01:04"},
		"stuck":       {saved(500, 500, 500, 0, 0, 0, 0, 0), nil, "stuck for 5 minutes, since 01:03; MakeMKV keeps trying"},
		"going on": {saved(500, 500, 500, 500, 500, 500, 0, 0, 0, 0, 500, 500, 500), nil,
			"was stuck for 5 minutes, going on since 01:11"},
		"long over": {saved(append([]int64{500, 0, 0, 0}, repeat(40, 500)...)...), nil, "nothing unusual"},
		"slow":      {saved(600, 600, 600, 600, 600, 600, 60, 60, 60), nil, "slow: 1 MB/s, it was 10 before"},
		"second attempt": {saved(500, 500, 500), func(r *job.Rip) {
			r.File, r.Title, r.Number, r.Of, r.FileBytes, r.FileTotal, r.FailedAt = "x_t01.mkv", 1, 1, 2, 2.38e9, 12.5e9, 2.29e9
			r.Errors, r.LastError, r.Where = 12, start, "look for dirt or scratches 12–15 mm from the outer edge"
		}, "title 1 (1 of 2): 2.4 GB of about 12.5 GB | this is about where the last attempt failed (2.3 GB) | " +
			"12 read errors, the last one at 01:00; look for dirt or scratches 12–15 mm from the outer edge"},
	} {
		if c.more != nil {
			c.more(c.rip)
		}
		if got := strings.Join(Summary(c.rip, c.rip.History[len(c.rip.History)-1].At), " | "); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func repeat(n int, mb int64) (out []int64) {
	for range n {
		out = append(out, mb)
	}
	return out
}
