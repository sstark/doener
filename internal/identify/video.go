package identify

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"reflect"
	"slices"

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
	l := job.ParseLabel(j.Label)
	if n := job.ParseLabel(j.DiscName); n.Title != "" {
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
func (x *Identifier) work(ctx context.Context, j *job.Job, l job.Label) (work tmdb.Work, source string, q *job.Question, err error) {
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
		for _, s := range []string{job.ParseLabel(j.DiscName).Title, l.Title} {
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
		if l.Title != "" || job.ParseLabel(j.DiscName).Title != "" {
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
func looksLikeTV(files []job.File, l job.Label) bool {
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
