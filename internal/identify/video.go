package identify

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"

	"github.com/sstark/doener/internal/discdb"
	"github.com/sstark/doener/internal/httpx"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/tmdb"
)

// PAL discs run faster than the original film.
const palSpeedup = 25 / 23.976

type candidate struct {
	tmdb.Work
	score float64
}

func (c candidate) label() string {
	kind := "movie"
	if c.TV {
		kind = "TV show"
	}
	s := fmt.Sprintf("%s (%d), %s", c.Title, c.Year, kind)
	if c.Original != "" && c.Original != c.Title {
		s += ", original title " + c.Original
	}
	if c.Runtime > 0 {
		s += fmt.Sprintf(", %d min", c.Runtime)
	}
	return s
}

func (x *Identifier) video(ctx context.Context, j *job.Job) (*job.Identity, *job.Question, error) {
	l := ParseLabel(j.Label)
	if n := ParseLabel(j.DiscName); n.Title != "" {
		l.Season, l.Disc = cmp.Or(l.Season, n.Season), cmp.Or(l.Disc, n.Disc)
	}
	if id, err := x.discDB(ctx, j); id != nil || err != nil {
		return id, nil, err
	}
	work, source, q, err := x.work(ctx, j, l)
	if q != nil || err != nil {
		return nil, q, err
	}
	id := &job.Identity{Type: "movie", TMDBID: work.ID, Title: work.Title, Year: work.Year, Disc: l.Disc, Source: source, Original: work.Language, Runtime: work.Runtime}
	if !work.TV {
		id.Items = assignMovie(j.Files, work.Runtime)
		return id, nil, nil
	}
	id.Type = "tv"
	return x.show(ctx, j, l, work, id)
}

// discDB looks for this very disc in TheDiscDB. That settles everything,
// whatever the label says. An unavailable database is no reason to wait.
func (x *Identifier) discDB(ctx context.Context, j *job.Job) (*job.Identity, error) {
	if x.Discs == nil || !reflect.DeepEqual(j.Decision, job.Decision{Add: j.Decision.Add}) {
		return nil, nil
	}
	d, err := x.Discs.Lookup(ctx, discTitles(j.Files))
	if err != nil {
		log.Printf("%s: %v", j.ID, err)
		return nil, ctx.Err()
	}
	if d == nil || len(d.Matches) == 0 {
		return nil, nil
	}
	id := &job.Identity{Type: "movie", TMDBID: d.TMDBID, Title: d.Title, Year: d.Year, Disc: d.Number,
		Items: map[int]job.Item{}, Source: "TheDiscDB"}
	if d.TMDBID != 0 { // for the title in the user's language
		w, err := x.TMDB.Get(ctx, d.TV, d.TMDBID)
		if err == nil {
			id.Title, id.Year, id.Original, id.Runtime = w.Title, w.Year, w.Language, w.Runtime
		} else if !errors.Is(err, tmdb.ErrNoKey) && !errors.Is(err, httpx.ErrNotFound) {
			return nil, err
		}
	}
	content := false
	seasons := map[int]bool{}
	for i, f := range j.Files {
		m, ok := d.Matches[i]
		item := job.Item{Role: job.RoleExtra, Title: m.Name}
		switch {
		case ok && d.TV && len(m.Episodes) > 0:
			item.Role, item.Episodes = job.RoleEpisode, m.Episodes
			seasons[m.Season] = true
			id.Season, content = m.Season, true
		case !ok && f.Seconds > 0.8*mainSeconds(j.Files):
			item.Role = job.RoleSkip // probably the main title in disguise
		}
		id.Items[f.Title] = item
	}
	if !d.TV {
		id.Items = movieItems(j, d)
	}
	if !content && d.TV || len(seasons) > 1 {
		return nil, nil // not detailed enough, or too complicated
	}
	if d.TV {
		id.Type = "tv"
		if d.TMDBID != 0 {
			eps, err := x.TMDB.Season(ctx, d.TMDBID, id.Season)
			if err != nil && !errors.Is(err, tmdb.ErrNoKey) && !errors.Is(err, httpx.ErrNotFound) {
				return nil, err
			}
			id.InSeason = len(eps)
			for t, item := range id.Items {
				if name := episodeTitle(eps, item.Episodes); name != "" {
					item.Title = name
					id.Items[t] = item
				}
			}
		}
	}
	return id, nil
}

// movieItems gives the titles of a movie the roles that TheDiscDB says.
func movieItems(j *job.Job, d *discdb.Disc) map[int]job.Item {
	items := map[int]job.Item{}
	var movies []job.File
	for i, f := range j.Files {
		m := d.Matches[i]
		if m.Type != "MainMovie" {
			continue
		}
		item := job.Item{Role: job.RoleMain, Title: m.Name}
		if Similarity(m.Name, d.Title) > 0.9 {
			item.Title = "" // not the name of a version
		}
		if len(movies) > 0 {
			item.Role = job.RoleVersion
		}
		items[f.Title] = item
		movies = append(movies, f)
	}
	for i, f := range j.Files {
		m, ok := d.Matches[i]
		switch {
		case m.Type == "MainMovie":
		case !ok && slices.ContainsFunc(movies, func(o job.File) bool { return sameVideo(j, f, o) }):
			items[f.Title] = job.Item{Role: job.RoleVersion} // with other languages
		case !ok && f.Seconds > 0.8*mainSeconds(j.Files):
			items[f.Title] = job.Item{Role: job.RoleSkip} // probably the main title in disguise
		default:
			items[f.Title] = job.Item{Role: job.RoleExtra, Title: m.Name}
		}
	}
	return items
}

func discTitles(files []job.File) (out []discdb.Title) {
	for _, f := range files {
		out = append(out, discdb.Title{Bytes: f.DiscBytes, Seconds: cmp.Or(f.DiscSeconds, f.Seconds), Source: f.Source})
	}
	return out
}

// work decides which movie or show it is.
func (x *Identifier) work(ctx context.Context, j *job.Job, l Label) (work tmdb.Work, source string, q *job.Question, err error) {
	d := j.Decision
	switch {
	case d.TMDBID != 0:
		work, err = x.TMDB.Get(ctx, d.Type == "tv", d.TMDBID)
		return work, "your answer", nil, err
	case d.Title != "":
		return tmdb.Work{TV: d.Type == "tv", Title: d.Title, Year: d.Year}, "your answer", nil, nil
	}

	var queries []string
	if d.Query != "" {
		queries = []string{d.Query}
	} else {
		for _, s := range []string{ParseLabel(j.DiscName).Title, l.Title} {
			if s != "" && !slices.Contains(queries, s) {
				queries = append(queries, s)
			}
		}
	}
	tv := looksLikeTV(j.Files, l)
	cands, err := x.search(ctx, queries, d.Type, tv, j.Files)
	if errors.Is(err, tmdb.ErrNoKey) {
		return work, "", ask(job.AskWork, "What is this disc? (There is no TMDB key configured, so I can't look it up.)"), nil
	}
	if err != nil {
		return work, "", nil, err
	}
	if x.AI != nil && d.Query == "" && (len(cands) == 0 || cands[0].score < 0.8) {
		clues := fmt.Sprintf("Volume label: %q\nDisc name: %q\nLongest title: %.0f minutes, %d titles",
			j.Label, j.DiscName, mainSeconds(j.Files)/60, len(j.Files))
		if l.Title != "" || ParseLabel(j.DiscName).Title != "" {
			titles, err := x.AI.Titles(ctx, clues)
			if err != nil {
				log.Printf("AI is not available: %v", err)
			}
			more, err := x.search(ctx, titles, d.Type, tv, j.Files)
			if err != nil {
				return work, "", nil, err
			}
			for _, c := range more {
				// The title is the AI's guess, so a perfect match proves little.
				c.score -= 0.3
				if !slices.ContainsFunc(cands, func(o candidate) bool { return o.ID == c.ID && o.TV == c.TV }) {
					cands = append(cands, c)
				}
			}
			sortCandidates(cands)
		}
	}
	if len(cands) == 0 {
		return work, "", ask(job.AskWork, "What is this disc? I found nothing that fits."), nil
	}
	clear := len(cands) == 1 || cands[0].score-cands[1].score >= 0.1
	if cands[0].score >= 0.9 && clear {
		return cands[0].Work, "label and running time", nil, nil
	}

	cands = cands[:min(len(cands), 8)]
	hint := ""
	if x.AI != nil {
		var options []string
		for _, c := range cands {
			options = append(options, c.label()+". "+shorten(c.Overview, 300))
		}
		dialogue, pictures := x.evidence(ctx, j, longest(j))
		task := fmt.Sprintf(`Which movie or TV show is on this disc? Volume label %q, disc name %q,
longest title %.0f minutes, %d titles in total.`, j.Label, j.DiscName, mainSeconds(j.Files)/60, len(j.Files))
		if dialogue != "" {
			task += " Some of the dialogue of the longest title:\n\n" + dialogue
		} else {
			task += " The pictures are from the longest title."
		}
		v := x.choose(ctx, task, options, pictures)
		if ctx.Err() != nil {
			return work, "", nil, ctx.Err()
		}
		if v.Choice >= 0 {
			c := cands[v.Choice]
			if v.Confidence >= x.Config.AI.MinConfidence && c.score >= 0.5 {
				return c.Work, "AI: " + v.Reason, nil, nil
			}
			hint = fmt.Sprintf(" The AI thinks it is %q (%.0f%%): %s", c.Title, v.Confidence*100, v.Reason)
			cands = append([]candidate{c}, slices.Delete(slices.Clone(cands), v.Choice, v.Choice+1)...)
		}
	}
	var choices []job.Choice
	for _, c := range cands {
		dec := job.Decision{Type: "movie", TMDBID: c.ID}
		if c.TV {
			dec.Type = "tv"
		}
		choices = append(choices, job.Choice{Label: c.label(), Image: c.Poster, Decision: dec})
	}
	return work, "", ask(job.AskWork, "What is this disc?"+hint, choices...), nil
}

func sortCandidates(c []candidate) {
	slices.SortStableFunc(c, func(a, b candidate) int { return cmp.Compare(b.score, a.score) })
}

func (x *Identifier) search(ctx context.Context, queries []string, only string, tvLikely bool, files []job.File) ([]candidate, error) {
	var out []candidate
	for _, q := range queries {
		for _, tv := range []bool{false, true} {
			if only == "movie" && tv || only == "tv" && !tv {
				continue
			}
			works, err := x.TMDB.Search(ctx, tv, q)
			if err != nil {
				return nil, err
			}
			for _, w := range works[:min(len(works), 6)] {
				c := candidate{Work: w, score: max(Similarity(q, w.Title), Similarity(q, w.Original))}
				if tv != tvLikely && only == "" {
					c.score -= 0.25
				}
				i := slices.IndexFunc(out, func(o candidate) bool { return o.ID == w.ID && o.TV == tv })
				if i < 0 {
					out = append(out, c)
				} else if c.score > out[i].score {
					out[i].score = c.score
				}
			}
		}
	}
	sortCandidates(out)
	for i := range out[:min(len(out), 8)] {
		c := &out[i]
		if c.TV {
			continue
		}
		w, err := x.TMDB.Get(ctx, false, c.ID)
		if err != nil {
			return nil, err
		}
		c.Runtime = w.Runtime
		// Any version may be the one TMDB knows.
		bonus := math.Inf(-1)
		for _, f := range files {
			if f.Seconds >= sameWork*mainSeconds(files) {
				bonus = max(bonus, runtimeBonus(f.Seconds, w.Runtime))
			}
		}
		c.score += bonus
	}
	sortCandidates(out)
	return out, nil
}

// runtimeDiff is the relative difference to the official running time.
func runtimeDiff(seconds float64, minutes int) float64 {
	official := float64(minutes) * 60
	return min(math.Abs(seconds-official), math.Abs(seconds*palSpeedup-official)) / official
}

func runtimeBonus(seconds float64, minutes int) float64 {
	if minutes == 0 || seconds == 0 {
		return -0.05
	}
	switch diff := runtimeDiff(seconds, minutes); {
	case diff <= 0.025:
		return 0.15
	case diff <= 0.08:
		return 0
	case diff <= 0.2:
		return -0.1 // may be another cut
	default:
		return -0.25
	}
}

func mainSeconds(files []job.File) float64 {
	longest := 0.0
	for _, f := range files {
		longest = max(longest, f.Seconds)
	}
	return longest
}

func longest(j *job.Job) string {
	return slices.MaxFunc(j.Files, func(a, b job.File) int { return cmp.Compare(a.Seconds, b.Seconds) }).Name
}

// looksLikeTV: a season in the label, or several titles of similar length.
func looksLikeTV(files []job.File, l Label) bool {
	if l.Season > 0 {
		return true
	}
	for _, a := range files {
		if a.Seconds < 18*60 || a.Seconds > 100*60 {
			continue
		}
		similar := 0
		for _, b := range files {
			if math.Abs(a.Seconds-b.Seconds) < 0.15*a.Seconds {
				similar++
			}
		}
		if similar >= 3 {
			return true
		}
	}
	return false
}

// sameWork is how long a title has to be, compared to the longest one, to
// count as another version of the movie. Theatrical cuts can be much shorter.
const sameWork = 0.7

// assignMovie sorts the titles into main feature, other versions and extras.
func assignMovie(files []job.File, minutes int) map[int]job.Item {
	items := map[int]job.Item{}
	longest := mainSeconds(files)
	bonusDisc := minutes > 0 && longest < 0.6*float64(minutes)*60
	mainTitle, bestDiff := -1, math.Inf(1)
	for _, f := range files {
		if bonusDisc || f.Seconds < sameWork*longest {
			items[f.Title] = job.Item{Role: job.RoleExtra}
			continue
		}
		items[f.Title] = job.Item{Role: job.RoleVersion}
		diff := longest - f.Seconds
		if minutes > 0 {
			diff = runtimeDiff(f.Seconds, minutes)
		}
		if diff < bestDiff {
			mainTitle, bestDiff = f.Title, diff
		}
	}
	if mainTitle >= 0 {
		items[mainTitle] = job.Item{Role: job.RoleMain}
	}
	return items
}

func (x *Identifier) show(ctx context.Context, j *job.Job, l Label, work tmdb.Work, id *job.Identity) (*job.Identity, *job.Question, error) {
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
	if j.Decision.Episodes != nil {
		id.Items = episodeItems(j.Files, j.Decision.Episodes, eps)
		id.Source = "your answer"
		return id, nil, nil
	}

	first, known := x.firstEpisode(id, l.Disc, len(j.Files))
	plan := planEpisodes(j.Files, eps, first)
	order := plan.mapping
	if len(plan.episodes) == 0 {
		return nil, ask(job.AskEpisodes, fmt.Sprintf("None of the titles looks like an episode of %s, season %d.", work.Title, id.Season),
			job.Choice{Label: "They are all extras", Decision: job.Decision{Episodes: order}}), nil
	}
	accept := func(m map[int][]int, source string) (*job.Identity, *job.Question, error) {
		id.Items, id.Source = episodeItems(j.Files, m, eps), source
		return id, nil, nil
	}
	// Other editions of the same episodes, recognized by their exact length.
	if m := x.knownEpisodes(ctx, j, work.ID, id.Season); len(m) > 0 {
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
	start, sure := matchRuntimes(j.Files, eps, plan.episodes)
	if plan.clean && x.Config.Identify.TrustDiscOrder {
		switch {
		case known && (!sure || start == first):
			return accept(order, "disc order")
		case !known && sure:
			return accept(planEpisodes(j.Files, eps, start).mapping, "running times")
		}
	}

	var notes []string
	var aiMap map[int][]int
	if x.AI != nil && len(eps) > 0 && plan.clean {
		v := x.watch(ctx, j, work, id.Season, eps, plan.episodes)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		notes = v.notes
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
	if len(notes) > 0 {
		text += "\nAI: " + strings.Join(notes, "\nAI: ")
	}
	choices := []job.Choice{{Label: "In disc order: " + describe(order, eps), Decision: job.Decision{Episodes: order}}}
	if aiMap != nil {
		choices = append(choices, job.Choice{Label: "As the AI sees it: " + describe(aiMap, eps), Decision: job.Decision{Episodes: aiMap}})
	}
	return nil, ask(job.AskEpisodes, text, choices...), nil
}

// firstEpisode works out where the disc starts. known is false for a guess.
func (x *Identifier) firstEpisode(id *job.Identity, disc, titles int) (first int, known bool) {
	if disc == 1 {
		return 1, true
	}
	previous, highest := 0, 0
	jobs, err := x.Store.List()
	if err != nil {
		log.Printf("job list: %v", err)
	}
	for _, o := range jobs {
		i := o.Identity
		if i == nil || i.Type != "tv" || i.Season != id.Season || i.TMDBID != id.TMDBID || i.Title != id.Title {
			continue
		}
		for _, item := range i.Items {
			for _, e := range item.Episodes {
				highest = max(highest, e)
				if disc > 0 && i.Disc == disc-1 {
					previous = max(previous, e)
				}
			}
		}
	}
	switch {
	case previous > 0:
		return previous + 1, true
	case highest > 0 && disc == 0:
		return highest + 1, false
	case disc > 1:
		return (disc-1)*titles + 1, false
	}
	return 1, false
}

// knownEpisodes maps titles to episodes with the help of TheDiscDB.
func (x *Identifier) knownEpisodes(ctx context.Context, j *job.Job, tmdbID, season int) map[int][]int {
	if x.Discs == nil || tmdbID == 0 {
		return nil
	}
	found, err := x.Discs.Episodes(ctx, tmdbID, season, discTitles(j.Files))
	if err != nil {
		log.Printf("%s: %v", j.ID, err)
	}
	out := map[int][]int{}
	for i, m := range found {
		out[j.Files[i].Title] = m.Episodes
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

type episodePlan struct {
	mapping  map[int][]int // complete proposal, by title
	episodes []int         // titles that are single episodes
	clean    bool          // nothing odd like double episodes or too many titles
}

// planEpisodes numbers the titles in disc order.
func planEpisodes(files []job.File, eps []tmdb.Episode, first int) episodePlan {
	files = slices.Clone(files)
	slices.SortFunc(files, func(a, b job.File) int { return cmp.Compare(a.Title, b.Title) })
	typical := typicalSeconds(files, eps)
	p := episodePlan{mapping: map[int][]int{}, clean: true}
	fits := func(f job.File, n float64) bool { return f.Seconds > 0.65*n*typical && f.Seconds < 1.4*n*typical }
	sum := 0.0
	for _, f := range files {
		if fits(f, 1) {
			sum += f.Seconds
		}
	}
	last := math.MaxInt
	if len(eps) > 0 {
		last = eps[len(eps)-1].Number
	}
	next := first
	for _, f := range files {
		switch {
		case fits(f, 1):
			if next > last {
				p.mapping[f.Title], p.clean = []int{}, false
				continue
			}
			p.mapping[f.Title] = []int{next}
			p.episodes = append(p.episodes, f.Title)
			next++
		case sum > 0 && math.Abs(f.Seconds-sum) < 0.03*sum:
			p.mapping[f.Title] = []int{job.LeaveOut} // "play all"
			if fits(f, 2) {
				p.clean = false // or a double episode next to two single ones?
			}
		case fits(f, 2) && next+1 <= last:
			p.mapping[f.Title] = []int{next, next + 1}
			p.episodes = append(p.episodes, f.Title)
			p.clean = false
			next += 2
		default:
			p.mapping[f.Title] = []int{}
		}
	}
	return p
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
