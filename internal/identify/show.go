package identify

import (
	"context"
	"fmt"
	"log"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/tmdb"
)

func (x *Identifier) show(ctx context.Context, j *job.Job, l job.Label, work tmdb.Work, id *job.Identity) (*job.Identity, *job.Question, error) {
	switch {
	case j.Decision.Season != nil:
		id.Season = *j.Decision.Season
	case l.Season > 0 && (len(work.Seasons) == 0 || slices.Contains(work.Seasons, l.Season)):
		id.Season = l.Season
	default:
		if len(work.Seasons) == 0 && work.ID != 0 { // straight from the search
			w, err := x.TMDB.Get(ctx, true, work.ID)
			if err != nil {
				return nil, nil, err
			}
			work = w
		}
		var regular []int
		for _, s := range work.Seasons {
			if s > 0 {
				regular = append(regular, s)
			}
		}
		if len(regular) == 1 {
			id.Season = regular[0]
			break
		}
		var choices []job.Choice
		for _, s := range regular {
			choices = append(choices, job.Choice{Label: fmt.Sprintf("Season %d", s), Image: work.SeasonPosters[s], Decision: job.Decision{Season: &s}})
		}
		return nil, ask(job.AskSeason, fmt.Sprintf("Which season of %s is this?", work.Title), choices...), nil
	}

	var eps []tmdb.Episode
	if work.ID != 0 {
		var err error
		if eps, err = x.TMDB.Season(ctx, work.ID, id.Season); err != nil {
			return nil, nil, err
		}
	}
	id.InSeason = len(eps)
	// Titles that could not be ripped take part, or all after them would be wrong.
	all := slices.Concat(j.Files, j.Lost())
	var doubts []string
	if d := j.Decision.Episodes; d != nil {
		if doubts = unanswered(all, eps, d); len(doubts) == 0 {
			id.Items, id.Absent = episodeItems(j.Files, d, eps), absent(j, d)
			id.Source = "your answer"
			return id, nil, nil
		}
	}

	start := x.firstEpisode(id, j, planEpisodes(all, eps, 1).first(all), len(all))
	first, known := start.episode, start.known
	plan := planEpisodes(all, eps, first)
	order := plan.mapping
	if len(plan.episodes) == 0 {
		return nil, ask(job.AskEpisodes, fmt.Sprintf("None of the titles looks like an episode of %s, season %d.", work.Title, id.Season),
			job.Choice{Label: "They are all extras", Decision: job.Decision{Episodes: order}}), nil
	}
	if known {
		doubts = slices.Concat(doubts, start.doubts, runtimeDoubts(all, eps, plan), start.alone(all, eps, plan), x.taken(id, j, plan))
	}
	if j.Partial && j.Decision.Episodes == nil {
		doubts = append(doubts, "these are only the titles that an earlier attempt could not read, so their place among the episodes is unknown")
	}
	doubts = append(plan.doubts, doubts...)
	accept := func(m map[int][]int, source string) (*job.Identity, *job.Question, error) {
		id.Items, id.Absent, id.Source = episodeItems(j.Files, m, eps), absent(j, m), source
		return id, nil, nil
	}
	// Other editions of the same episodes, recognized by their exact length.
	if m := x.knownEpisodes(ctx, all, work.ID, id.Season); len(m) > 0 {
		merged := maps.Clone(order)
		unique := true
		seen := map[int]bool{}
		for _, t := range plan.episodes {
			if e, ok := m[t]; ok {
				merged[t] = e
			} else {
				unique = false
			}
			for _, e := range merged[t] {
				unique = unique && !seen[e]
				seen[e] = true
			}
		}
		if unique {
			return accept(merged, "episode lengths in TheDiscDB")
		}
	}
	// The order on the disc, unless the running times contradict.
	fitting, sure := matchRuntimes(all, eps, plan.episodes)
	if known && sure && fitting != first {
		doubts = append(doubts, fmt.Sprintf("by the running times, they would start with episode %d instead of %d", fitting, first))
	}
	if len(doubts) == 0 && x.Config.Identify.TrustDiscOrder {
		switch {
		case known:
			return accept(order, "disc order")
		case sure:
			found := planEpisodes(all, eps, fitting)
			if doubts = slices.Concat(found.doubts, x.taken(id, j, found)); len(doubts) == 0 {
				return accept(found.mapping, "running times")
			}
		}
	}

	var ai []string
	var aiMap map[int][]int
	if x.AI != nil && len(eps) > 0 && len(doubts) == 0 {
		v := x.watch(ctx, j, work, id.Season, eps, plan.episodes)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		ai = v.notes
		if v.unique && v.confident == len(plan.episodes) {
			return accept(v.merge(order), "AI recognized every episode")
		}
		if known && v.confident*2 >= len(plan.episodes) && v.agrees(order) {
			return accept(order, "disc order, confirmed by the AI")
		}
		if v.unique && len(v.mapping) == len(plan.episodes) && !v.agrees(order) {
			aiMap = v.merge(order)
		}
	}
	text := fmt.Sprintf("Which episodes of %s, season %d are these?", work.Title, id.Season)
	for _, d := range doubts {
		text += "\nNot clear: " + d
	}
	for _, n := range ai {
		text += "\nAI: " + n
	}
	choices := []job.Choice{{Label: "In disc order: " + describe(order, eps), Decision: job.Decision{Episodes: order}}}
	if aiMap != nil {
		choices = append(choices, job.Choice{Label: "As the AI sees it: " + describe(aiMap, eps), Decision: job.Decision{Episodes: aiMap}})
	}
	return nil, ask(job.AskEpisodes, text, choices...), nil
}

// knownEpisodes maps titles to episodes with the help of TheDiscDB.
func (x *Identifier) knownEpisodes(ctx context.Context, files []job.File, tmdbID, season int) map[int][]int {
	if x.Discs == nil || tmdbID == 0 {
		return nil
	}
	found, err := x.Discs.Episodes(ctx, tmdbID, season, discTitles(files))
	if err != nil {
		log.Printf("season %d: %v", season, err)
	}
	out := map[int][]int{}
	for i, m := range found {
		out[files[i].Title] = m.Episodes
	}
	return out
}

// matchRuntimes finds the first episode from which on the official running
// times fit the titles. sure means that one start fits clearly better than all
// others, which takes episodes of different lengths.
func matchRuntimes(files []job.File, eps []tmdb.Episode, titles []int) (start int, sure bool) {
	if len(titles) == 0 || len(titles) > len(eps) {
		return 0, false
	}
	best, second := math.Inf(1), math.Inf(1)
	for s := range len(eps) - len(titles) + 1 {
		worst := 0.0
		for k, t := range titles {
			e := eps[s+k]
			i := slices.IndexFunc(files, func(f job.File) bool { return f.Title == t })
			if e.Runtime == 0 || e.Number != eps[s].Number+k {
				return 0, false
			}
			worst = max(worst, math.Abs(files[i].Seconds/60-float64(e.Runtime)))
		}
		if worst < best {
			start, best, second = eps[s].Number, worst, best
		} else {
			second = min(second, worst)
		}
	}
	// A single title proves little unless its length is really special.
	margin := 3.0
	if len(titles) < 3 {
		margin = 6
	}
	return start, best <= 1.5 && second-best >= margin
}

// typicalSeconds is the usual episode length: from TMDB, or else the length
// most titles have in common.
func typicalSeconds(files []job.File, eps []tmdb.Episode) float64 {
	var runtimes []int
	for _, e := range eps {
		if e.Runtime > 0 {
			runtimes = append(runtimes, e.Runtime)
		}
	}
	if len(runtimes) > 0 {
		slices.Sort(runtimes)
		return float64(runtimes[len(runtimes)/2]) * 60
	}
	best, count := 0.0, 0
	for _, a := range files {
		n := 0
		for _, b := range files {
			if math.Abs(a.Seconds-b.Seconds) < 0.2*a.Seconds {
				n++
			}
		}
		if a.Seconds >= 15*60 && n > count {
			best, count = a.Seconds, n
		}
	}
	return best
}

type watched struct {
	mapping   map[int][]int
	unique    bool
	confident int
	sure      map[int]bool
	notes     []string
}

// merge replaces the episodes in base with the AI's.
func (w watched) merge(base map[int][]int) map[int][]int {
	out := map[int][]int{}
	for t, e := range base {
		if m, ok := w.mapping[t]; ok {
			e = m
		}
		out[t] = e
	}
	return out
}

// agrees reports whether no confident verdict contradicts the plan.
func (w watched) agrees(plan map[int][]int) bool {
	for t := range w.sure {
		if !slices.Equal(w.mapping[t], plan[t]) {
			return false
		}
	}
	return true
}

// watch shows pictures of every title to the AI.
func (x *Identifier) watch(ctx context.Context, j *job.Job, work tmdb.Work, season int, eps []tmdb.Episode, titles []int) watched {
	w := watched{mapping: map[int][]int{}, sure: map[int]bool{}, unique: true}
	var options []string
	for _, e := range eps {
		options = append(options, fmt.Sprintf("%q: %s", e.Name, shorten(e.Overview, 600)))
	}
	seen := map[int]bool{}
	for _, t := range titles {
		i := slices.IndexFunc(j.Files, func(f job.File) bool { return f.Title == t })
		if i < 0 {
			w.notes = append(w.notes, fmt.Sprintf("title %d is missing", t))
			continue
		}
		dialogue, pictures := x.evidence(ctx, j, j.Files[i].Name)
		if dialogue == "" {
			// Pictures alone are not enough to tell episodes apart.
			w.notes = append(w.notes, fmt.Sprintf("title %d: no subtitles to go by", t))
			continue
		}
		v := x.choose(ctx, fmt.Sprintf("This is some of the dialogue of one episode of the TV show %q, season %d:\n\n%s\nWhich episode is it?",
			work.Title, season, dialogue), options, pictures)
		if ctx.Err() != nil {
			return w
		}
		if v.Choice < 0 {
			w.notes = append(w.notes, fmt.Sprintf("title %d: no idea", t))
			continue
		}
		e := eps[v.Choice]
		w.notes = append(w.notes, fmt.Sprintf("title %d is episode %d (%.0f%%): %s", t, e.Number, v.Confidence*100, shorten(v.Reason, 200)))
		w.unique = w.unique && !seen[e.Number]
		seen[e.Number] = true
		w.mapping[t] = []int{e.Number}
		if v.Confidence >= x.Config.AI.MinConfidence {
			w.confident++
			w.sure[t] = true
		}
	}
	return w
}

func episodeTitle(eps []tmdb.Episode, nums []int) string {
	var names []string
	for _, e := range eps {
		if slices.Contains(nums, e.Number) {
			names = append(names, e.Name)
		}
	}
	return strings.Join(names, " + ")
}

func episodeItems(files []job.File, m map[int][]int, eps []tmdb.Episode) map[int]job.Item {
	items := map[int]job.Item{}
	for _, f := range files {
		nums := m[f.Title]
		switch {
		case len(nums) == 0:
			items[f.Title] = job.Item{Role: job.RoleExtra}
		case nums[0] == job.LeaveOut:
			items[f.Title] = job.Item{Role: job.RoleSkip}
		default:
			items[f.Title] = job.Item{Role: job.RoleEpisode, Episodes: nums, Title: episodeTitle(eps, nums)}
		}
	}
	return items
}

// describe prints a mapping, e.g. "0=1 (Pilot), 1=2 (Second), 2=extra".
func describe(m map[int][]int, eps []tmdb.Episode) string {
	var titles []int
	for t := range m {
		titles = append(titles, t)
	}
	slices.Sort(titles)
	var parts []string
	for _, t := range titles {
		nums := m[t]
		s := fmt.Sprintf("%d=", t)
		switch {
		case len(nums) == 0:
			s += "extra"
		case nums[0] == job.LeaveOut:
			s += "skip"
		default:
			for i, n := range nums {
				if i > 0 {
					s += "+"
				}
				s += fmt.Sprint(n)
				if k := slices.IndexFunc(eps, func(e tmdb.Episode) bool { return e.Number == n }); k >= 0 && eps[k].Name != "" {
					s += " (" + eps[k].Name + ")"
				}
			}
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", ")
}
