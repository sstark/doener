package identify

import (
	"cmp"
	"fmt"
	"log"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/tmdb"
)

// A wrong episode number is worse than a question. So whatever speaks against
// the numbering is a doubt, and with a single doubt the user is asked.

type episodePlan struct {
	mapping  map[int][]int // complete proposal, by title
	episodes []int         // titles that are episodes, in their order
	doubts   []string
}

// first returns the file with the first episode, or nil.
func (p episodePlan) first(files []job.File) *job.File {
	if len(p.episodes) == 0 {
		return nil
	}
	return fileOf(files, p.episodes[0])
}

func fileOf(files []job.File, title int) *job.File {
	if i := slices.IndexFunc(files, func(f job.File) bool { return f.Title == title }); i >= 0 {
		return &files[i]
	}
	return nil
}

// planEpisodes numbers the titles in the order of the disc.
func planEpisodes(files []job.File, eps []tmdb.Episode, first int) episodePlan {
	files = slices.Clone(files)
	slices.SortFunc(files, func(a, b job.File) int { return cmp.Compare(a.Title, b.Title) })
	typical := typicalSeconds(files, eps)
	fits := func(f job.File, n float64) bool { return f.Seconds > 0.65*n*typical && f.Seconds < 1.4*n*typical }
	var single []job.File
	for _, f := range files {
		if fits(f, 1) {
			single = append(single, f)
		}
	}
	single, extras, doubts := discOrder(single)
	p := episodePlan{mapping: map[int][]int{}, doubts: doubts}
	sum := 0.0
	for _, f := range single {
		sum += f.Seconds
	}
	last := math.MaxInt
	if len(eps) > 0 {
		last = eps[len(eps)-1].Number
	}
	next := first
	for _, f := range files {
		switch {
		case slices.Contains(extras, f.Title):
			p.mapping[f.Title] = []int{}
		case fits(f, 1):
			f, single = single[0], single[1:]
			if next > last {
				p.mapping[f.Title] = []int{}
				p.doubts = append(p.doubts, fmt.Sprintf("title %d would be episode %d, but the season has only %d", f.Title, next, last))
				next++
				continue
			}
			p.mapping[f.Title] = []int{next}
			p.episodes = append(p.episodes, f.Title)
			next++
		case sum > 0 && math.Abs(f.Seconds-sum) < 0.03*sum:
			p.mapping[f.Title] = []int{job.LeaveOut} // "play all"
			if fits(f, 2) {
				p.doubts = append(p.doubts, fmt.Sprintf("title %d is either a double episode or the two others together", f.Title))
			}
		case fits(f, 2) && next+1 <= last:
			p.mapping[f.Title] = []int{next, next + 1}
			p.episodes = append(p.episodes, f.Title)
			p.doubts = append(p.doubts, fmt.Sprintf("title %d may be a double episode", f.Title))
			next += 2
		default:
			p.mapping[f.Title] = []int{}
		}
	}
	return p
}

// playlist returns the number of a playlist on a Blu-ray.
func playlist(f job.File) (n int, ok bool) {
	name, ok := strings.CutSuffix(strings.ToLower(filepath.Base(f.Source)), ".mpls")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(name)
	return n, err == nil
}

// discOrder sorts titles that are as long as an episode, and finds extras among
// them. MakeMKV's order means nothing on a Blu-ray, but the playlists of episodes
// are numbered one after the other. On a DVD there is only the order.
func discOrder(files []job.File) (episodes []job.File, extras []int, doubts []string) {
	files = slices.Clone(files)
	poor := fewerLanguages(files)
	numbered := 0
	for _, f := range files {
		if _, ok := playlist(f); ok {
			numbered++
		}
	}
	if numbered < len(files) || numbered == 0 {
		if numbered > 0 {
			doubts = append(doubts, "the playlist of some titles is unknown, and so is their order")
		}
		for _, t := range poor {
			doubts = append(doubts, fmt.Sprintf("title %d has fewer languages than others, so it may be an extra", t))
		}
		return files, nil, doubts
	}
	number := func(f job.File) int { n, _ := playlist(f); return n }
	slices.SortStableFunc(files, func(a, b job.File) int { return cmp.Compare(number(a), number(b)) })
	unbroken := func(files []job.File) bool {
		for i := range files[1:] {
			if number(files[i+1]) != number(files[i])+1 {
				return false
			}
		}
		return true
	}
	if len(poor) > 0 {
		var rich []job.File
		for _, f := range files {
			if !slices.Contains(poor, f.Title) {
				rich = append(rich, f)
			}
		}
		sure := unbroken(rich) && (len(poor) == 1 || len(poor) < len(rich))
		from, to := number(rich[0])-1, number(rich[len(rich)-1])+1
		for _, f := range files {
			if !slices.Contains(poor, f.Title) {
				continue
			}
			if n := number(f); sure && (n < from || n > to) {
				extras = append(extras, f.Title)
			} else {
				doubts = append(doubts, fmt.Sprintf("title %d (%s) has fewer languages than others, so it may be an extra", f.Title, f.Source))
			}
		}
	}
	files = slices.DeleteFunc(files, func(f job.File) bool { return slices.Contains(extras, f.Title) })
	if !unbroken(files) {
		var list []string
		for _, f := range files {
			list = append(list, fmt.Sprintf("title %d is %s", f.Title, f.Source))
		}
		doubts = append(doubts, "the playlists are not numbered one after the other: "+strings.Join(list, ", "))
	}
	return files, extras, doubts
}

// fewerLanguages returns titles that lack an audio language of another title
// without having one that the other lacks.
func fewerLanguages(files []job.File) (titles []int) {
	for _, f := range files {
		if slices.ContainsFunc(files, func(g job.File) bool { return lacksLanguages(f, g) }) {
			titles = append(titles, f.Title)
		}
	}
	return titles
}

func lacksLanguages(f, other job.File) bool {
	// Trimmed files don't have all languages of the disc any more.
	if f.Trimmed || other.Trimmed {
		return false
	}
	have, want := languages(f), languages(other)
	if len(have) == 0 || len(want) <= len(have) {
		return false
	}
	for l := range have {
		if !want[l] {
			return false
		}
	}
	return true
}

func languages(f job.File) map[string]bool {
	out := map[string]bool{}
	for _, a := range f.Audio {
		if a.Language != "" {
			out[a.Language] = true
		}
	}
	return out
}

// start is where the episodes of a disc begin.
type start struct {
	episode   int
	known     bool       // false for a guess
	continued bool       // the playlists go on where those of the disc before end
	before    []job.File // episodes of the disc before
	doubts    []string
}

// earlierDiscs returns the other archived discs of the season. Other editions
// don't count, as a DVD holds other episodes than a Blu-ray.
func (x *Identifier) earlierDiscs(id *job.Identity, j *job.Job) (out []*job.Job) {
	jobs, err := x.Store.List()
	if err != nil {
		log.Printf("job list: %v", err)
	}
	for _, o := range jobs {
		i := o.Identity
		if o.ID == j.ID || i == nil || i.Type != "tv" || i.Season != id.Season || i.TMDBID != id.TMDBID || i.Title != id.Title ||
			o.DiscType != j.DiscType || j.Fingerprint != "" && o.Fingerprint == j.Fingerprint {
			continue
		}
		out = append(out, o)
	}
	return out
}

// firstEpisode works out where the disc starts. f is its first episode.
func (x *Identifier) firstEpisode(id *job.Identity, j *job.Job, f *job.File, titles int) start {
	previous, highest, goesOn := 0, 0, 0
	unsure := false
	s := start{}
	for _, o := range x.earlierDiscs(id, j) {
		before := id.Disc > 1 && o.Identity.Disc == id.Disc-1
		episodes := episodesOf(o)
		for _, g := range slices.Concat(o.Files, o.Lost()) {
			nums, ok := episodes[g.Title]
			if !ok && before && g.Name == "" && g.Seconds > 15*60 {
				unsure = true // missing, and nobody knows which episode it is
			}
			for _, e := range nums {
				highest = max(highest, e)
				if before {
					previous = max(previous, e)
				}
			}
			if !before || len(nums) == 0 {
				continue
			}
			s.before = append(s.before, g)
			if f != nil {
				a, ok1 := playlist(g)
				b, ok2 := playlist(*f)
				if ok1 && ok2 && a+1 == b {
					goesOn = slices.Max(nums) + 1
				}
			}
		}
	}
	switch {
	case id.Disc == 1:
		s.episode, s.known = 1, true
	case previous > 0 && !unsure:
		s.episode, s.known = previous+1, true
	case highest > 0 && id.Disc == 0:
		s.episode = highest + 1
	case id.Disc > 1:
		s.episode = (id.Disc-1)*titles + 1
	default:
		s.episode = 1
	}
	s.continued = goesOn > 0 && goesOn == s.episode
	if s.known && goesOn > 0 && !s.continued {
		s.doubts = append(s.doubts, fmt.Sprintf("the disc before ends with episode %d, but by the playlists this one starts with %d", previous, goesOn))
	}
	return s
}

// episodesOf returns the episodes of all titles of a job, also of the missing ones.
func episodesOf(j *job.Job) map[int][]int {
	out := map[int][]int{}
	for t, item := range j.Identity.Items {
		out[t] = item.Episodes
	}
	for t, nums := range j.Identity.Absent {
		out[t] = nums
	}
	return out
}

// alone returns doubts about a disc with a single episode. There is nothing to
// compare it with, so it could as well be a long extra.
func (s start) alone(files []job.File, eps []tmdb.Episode, p episodePlan) (doubts []string) {
	if len(p.episodes) != 1 {
		return nil
	}
	f := fileOf(files, p.episodes[0])
	if slices.ContainsFunc(s.before, func(g job.File) bool { return lacksLanguages(*f, g) }) {
		doubts = append(doubts, fmt.Sprintf("title %d has fewer languages than the episodes before, so it may be an extra", f.Title))
	}
	if off, ok := runtimeOff(*f, eps, p.mapping[f.Title]); !s.continued && (!ok || math.Abs(off) > 2) {
		doubts = append(doubts, fmt.Sprintf("title %d is the only one as long as an episode, so it may be an extra", f.Title))
	}
	return doubts
}

// runtimeOff returns how many minutes longer the file is than the episode.
func runtimeOff(f job.File, eps []tmdb.Episode, nums []int) (minutes float64, ok bool) {
	if len(nums) != 1 {
		return 0, false
	}
	i := slices.IndexFunc(eps, func(e tmdb.Episode) bool { return e.Number == nums[0] })
	if i < 0 || eps[i].Runtime == 0 {
		return 0, false
	}
	return f.Seconds/60 - float64(eps[i].Runtime), true
}

// runtimeDoubts compares with the official running times. These are often
// rounded, so only clear contradictions count.
func runtimeDoubts(files []job.File, eps []tmdb.Episode, p episodePlan) (doubts []string) {
	var good, bad []int
	for i, t := range p.episodes {
		f := fileOf(files, t)
		off, ok := runtimeOff(*f, eps, p.mapping[t])
		if !ok {
			continue
		}
		if math.Abs(off) <= 2 {
			good = append(good, t)
		} else if math.Abs(off) > 5 {
			bad = append(bad, t)
		}
		for _, u := range p.episodes[i+1:] {
			g := fileOf(files, u)
			off2, ok := runtimeOff(*g, eps, p.mapping[u])
			swapped1, ok1 := runtimeOff(*f, eps, p.mapping[u])
			swapped2, ok2 := runtimeOff(*g, eps, p.mapping[t])
			if ok && ok1 && ok2 && math.Abs(swapped1)+math.Abs(swapped2)+6 < math.Abs(off)+math.Abs(off2) {
				doubts = append(doubts, fmt.Sprintf("by the running times, titles %d and %d are the other way round", t, u))
			}
		}
	}
	if len(doubts) == 0 && len(good) >= len(bad) {
		for _, t := range bad {
			doubts = append(doubts, fmt.Sprintf("title %d is %.0f minutes long, but episode %d is not", t, fileOf(files, t).Seconds/60, p.mapping[t][0]))
		}
	}
	return doubts
}

// taken returns episodes that another disc of the season already has.
func (x *Identifier) taken(id *job.Identity, j *job.Job, p episodePlan) (doubts []string) {
	for _, o := range x.earlierDiscs(id, j) {
		if o.Identity.Disc == id.Disc && id.Disc > 0 {
			continue // the same again, perhaps another copy
		}
		for _, nums := range episodesOf(o) {
			for _, t := range p.episodes {
				for _, e := range p.mapping[t] {
					if slices.Contains(nums, e) {
						doubts = append(doubts, fmt.Sprintf("title %d would be episode %d, but that is already in job %s (%s)", t, e, o.ID, cmp.Or(o.DiscName, o.Label)))
					}
				}
			}
		}
	}
	slices.Sort(doubts)
	return doubts
}

// absent returns the episodes of the missing titles.
func absent(j *job.Job, m map[int][]int) map[int][]int {
	out := map[int][]int{}
	for _, f := range j.Lost() {
		if nums, ok := m[f.Title]; ok {
			out[f.Title] = nums
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// unanswered finds titles that the answer of the user doesn't mention, because
// they were added later. They must not become extras silently.
func unanswered(files []job.File, eps []tmdb.Episode, answer map[int][]int) (doubts []string) {
	typical := typicalSeconds(files, eps)
	for _, f := range files {
		if _, ok := answer[f.Title]; !ok && f.Seconds > 0.65*typical {
			doubts = append(doubts, fmt.Sprintf("title %d is not in your earlier answer", f.Title))
		}
	}
	return doubts
}
