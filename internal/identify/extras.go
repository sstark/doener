package identify

import (
	"cmp"
	"math"

	"github.com/sstark/doener/internal/job"
)

// Extras returns the titles that are nothing but extras of a movie, judging by
// the lengths alone, because that is all there is before the disc is ripped.
// If it might as well be a show, there are none: it can still be decided later.
func Extras(j *job.Job) (ids []int) {
	l, n := job.ParseLabel(j.Label), job.ParseLabel(j.DiscName)
	l.Season = cmp.Or(l.Season, n.Season)
	longest := mainSeconds(j.Files)
	if longest < 60*60 || looksLikeTV(j.Files, l) {
		return nil
	}
	const extra = 0.6 // of the movie; some more than sameWork to be sure
	// Two episodes and a title that plays both are no movie with extras.
	for i, a := range j.Files {
		for _, b := range j.Files[i+1:] {
			if a.Seconds >= 18*60 && a.Seconds < extra*longest && math.Abs(a.Seconds-b.Seconds) < 0.15*a.Seconds &&
				math.Abs(a.Seconds+b.Seconds-longest) < 0.1*longest {
				return nil
			}
		}
	}
	for _, f := range j.Files {
		if f.Seconds < extra*longest {
			ids = append(ids, f.Title)
		}
	}
	return ids
}
