package identify

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/media"
	"github.com/sstark/doener/internal/tmdb"
)

// The check of finished episodes doesn't care how they were identified, and it
// never tells the AI which episode is expected.

type CheckResult string

const (
	Confirmed    CheckResult = "confirmed"
	Contradicted CheckResult = "contradicted"
	Unclear      CheckResult = "unclear"
	Lost         CheckResult = "missing" // could not be ripped
)

// Check is the result for one title.
type Check struct {
	Title    int
	Episodes []int // as filed, none if unknown
	Result   CheckResult
	Looks    int      // the episode it seems to be, if contradicted
	Why      []string // what speaks for the result, or why there is none
}

const (
	// A unanimous vote about the dialogue.
	dialogueWeight = 4.0
	// The most that a single name can count. Less than enough, because a name
	// can be missing in TMDB or belong to somebody else.
	nameWeight = 2.0
	// How far ahead of all others an episode has to be. Four of five votes are
	// enough, or two guest stars that are in no other episode.
	enough = 2.3
)

// Checkable tells why the episodes of a job can't be checked, or nil.
func Checkable(j *job.Job) error {
	switch {
	case j.State == job.Ripping:
		return fmt.Errorf("job %s is %s", j.ID, j.State)
	case j.Identity == nil:
		return errors.New("I don't know yet what it is, see: doener status")
	case j.Identity.Type != "tv":
		return errors.New("this is no show")
	case j.Identity.TMDBID == 0:
		return errors.New("this show was entered by hand, so there is nothing to compare it with")
	case len(filed(j)) == 0:
		return errors.New("there are no episodes")
	}
	return nil
}

// filed returns the titles that are episodes, in the order of the episodes.
func filed(j *job.Job) (files []job.File) {
	for _, f := range j.Files {
		if item := j.Identity.Items[f.Title]; item.Role == job.RoleEpisode && len(item.Episodes) > 0 {
			files = append(files, f)
		}
	}
	slices.SortStableFunc(files, func(a, b job.File) int {
		return slices.Compare(j.Identity.Items[a.Title].Episodes, j.Identity.Items[b.Title].Episodes)
	})
	return files
}

// CheckEpisodes compares the episodes of a job with their dialogue and credits.
// It changes nothing. progress is told what is being done.
func (x *Identifier) CheckEpisodes(ctx context.Context, j *job.Job, progress func(string)) ([]Check, error) {
	if err := Checkable(j); err != nil {
		return nil, err
	}
	if x.AI == nil {
		return nil, errors.New("this needs a local AI, see [ai] in the configuration")
	}
	if err := x.AI.Check(ctx); err != nil {
		return nil, fmt.Errorf("the AI is not available: %w", err)
	}
	id := j.Identity
	eps, err := x.TMDB.Season(ctx, id.TMDBID, id.Season)
	if err != nil {
		return nil, err
	}
	if len(eps) == 0 {
		return nil, fmt.Errorf("TMDB has no episodes of %s, season %d", id.Title, id.Season)
	}
	english := eps
	if media.Language(x.Config.TMDB.Language) != "en" {
		// The summaries are often better.
		if english, err = x.TMDB.SeasonIn(ctx, id.TMDBID, id.Season, "en-US"); err != nil {
			return nil, err
		}
	}
	options := summaries(eps, english)
	people := newCast(eps)

	// The files may be in the library, where nothing else must be written.
	if err := os.MkdirAll(x.Config.StagingDir, 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(x.Config.StagingDir, "check-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)

	files := filed(j)
	var seen []clues
	for i, f := range files {
		c := clues{title: f.Title, filed: id.Items[f.Title].Episodes}
		step := func(what string) { progress(fmt.Sprintf("title %d (%d of %d): %s", f.Title, i+1, len(files), what)) }
		path, err := whereabouts(j, f)
		if err != nil {
			c.problems = append(c.problems, err.Error())
			seen = append(seen, c)
			continue
		}
		step("reading the credits")
		sheets, err := media.Credits(ctx, path, tmp)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			c.problems = append(c.problems, "credits not readable: "+err.Error())
		} else {
			text, err := x.AI.Names(ctx, sheets)
			if err != nil {
				return nil, err
			}
			c.people = people.find(text)
		}
		if e, ahead := c.best(people, nil); ahead >= enough && slices.Contains(c.filed, e) {
			// Clear enough, and the subtitles take longer than everything else.
			seen = append(seen, c)
			continue
		}
		step("reading the subtitles")
		dialogue, err := x.dialogue(ctx, path, tmp)
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case errors.Is(err, media.ErrNoSubtitles) || err == nil && dialogue == "":
			c.problems = append(c.problems, "no subtitles")
		case err != nil:
			c.problems = append(c.problems, "subtitles not readable: "+err.Error())
		default:
			step("comparing the dialogue")
			v, err := x.AI.Choose(ctx, fmt.Sprintf("This is some of the dialogue of one episode of the TV show %q, season %d:\n\n%s\nWhich episode is it?",
				id.Title, id.Season, dialogue), options, nil)
			if err != nil {
				return nil, err
			}
			c.votes = map[int]float64{}
			for i, share := range v.Votes {
				if i >= 0 {
					c.votes[eps[i].Number] = share
				}
			}
			if len(c.votes) == 0 {
				c.problems = append(c.problems, "the dialogue fits no summary")
			}
		}
		seen = append(seen, c)
	}
	return withLost(j, judge(seen, people)), nil
}

// withLost adds the episodes that could not be ripped, in their place.
func withLost(j *job.Job, checks []Check) []Check {
	for _, f := range j.Lost() {
		c := Check{Title: f.Title, Result: Lost, Why: []string{"could not be ripped"}}
		if nums, ok := j.Identity.Absent[f.Title]; !ok {
			c.Why = append(c.Why, "nobody knows which episode it is")
		} else if len(nums) == 0 || nums[0] == job.LeaveOut {
			continue // no episode
		} else {
			c.Episodes = nums
		}
		checks = append(checks, c)
	}
	slices.SortStableFunc(checks, func(a, b Check) int {
		if len(a.Episodes) == 0 || len(b.Episodes) == 0 { // unknown ones last
			return cmp.Compare(len(b.Episodes), len(a.Episodes))
		}
		return slices.Compare(a.Episodes, b.Episodes)
	})
	return checks
}

// whereabouts returns the current path of a file, also if a move was interrupted.
func whereabouts(j *job.Job, f job.File) (string, error) {
	paths := []string{filepath.Join(j.Dir, f.Name)}
	if f.Dest != "" {
		paths = append(paths, f.Dest)
	}
	if f.Moved {
		slices.Reverse(paths)
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s is gone", paths[0])
}

// summaries describes the episodes for the AI, in both languages.
func summaries(eps, english []tmdb.Episode) (options []string) {
	for _, e := range eps {
		text := fmt.Sprintf("%q: %s", e.Name, shorten(e.Overview, 600))
		i := slices.IndexFunc(english, func(o tmdb.Episode) bool { return o.Number == e.Number })
		if i >= 0 && english[i].Overview != e.Overview {
			text += fmt.Sprintf(" / %q: %s", english[i].Name, shorten(english[i].Overview, 600))
		}
		options = append(options, text)
	}
	return options
}

// cast knows who is in the credits of which episode, according to TMDB.
type cast struct {
	episodes []int
	roles    map[string]map[int]string // by name and episode
}

func newCast(eps []tmdb.Episode) cast {
	c := cast{roles: map[string]map[int]string{}}
	for _, e := range eps {
		c.episodes = append(c.episodes, e.Number)
		add := func(p tmdb.Person, role string) {
			if c.roles[p.Name] == nil {
				c.roles[p.Name] = map[int]string{}
			}
			if c.roles[p.Name][e.Number] == "" {
				c.roles[p.Name][e.Number] = role
			}
		}
		for _, p := range e.Crew {
			switch p.Job {
			case "Director":
				add(p, "director")
			case "Writer", "Teleplay", "Story", "Screenplay":
				add(p, "writer")
			default:
				add(p, "crew")
			}
		}
		for _, p := range e.Guests {
			add(p, "guest star")
		}
	}
	return c
}

// weight tells how much a name says. Somebody in every episode says nothing.
func (c cast) weight(name string) float64 {
	return min(nameWeight, math.Log(float64(len(c.episodes))/float64(len(c.roles[name]))))
}

// covers reports whether TMDB knows about as many people for an episode as for
// the others. If not, the credits always seem to fit another one better.
func (c cast) covers(episode int) bool {
	count := map[int]int{}
	for _, in := range c.roles {
		for e := range in {
			count[e]++
		}
	}
	var all []int
	for _, e := range c.episodes {
		all = append(all, count[e])
	}
	slices.Sort(all)
	return count[episode] > 0 && count[episode]*3 >= all[len(all)/2]
}

// find returns the known people in a text that was read by the AI.
func (c cast) find(text string) (names []string) {
	var lines [][]string
	for l := range strings.Lines(text) {
		lines = append(lines, strings.Fields(fold(l, false)))
	}
	for _, name := range slices.Sorted(maps.Keys(c.roles)) {
		want := strings.Fields(fold(name, false))
		if slices.ContainsFunc(lines, func(l []string) bool { return hasName(l, want) }) {
			names = append(names, name)
		}
	}
	return names
}

// hasName looks for a name in the words of a line. In long names, a misread
// letter or two don't matter.
func hasName(line, name []string) bool {
	want := []rune(strings.Join(name, ""))
	if len(want) == 0 {
		return false
	}
	if len(name) == 1 { // could be a part of any other name
		return slices.Equal(line, name)
	}
	for n := max(1, len(name)-1); n <= len(name)+1; n++ {
		for i := 0; i+n <= len(line); i++ {
			if distance([]rune(strings.Join(line[i:i+n], "")), want) <= len(want)/8 {
				return true
			}
		}
	}
	return false
}

// distance is the number of letters to change, add or remove.
func distance(a, b []rune) int {
	row := make([]int, len(b)+1)
	for i := range row {
		row[i] = i
	}
	for i, r := range a {
		diagonal := row[0]
		row[0] = i + 1
		for k, s := range b {
			change := diagonal
			if r != s {
				change++
			}
			diagonal = row[k+1]
			row[k+1] = min(change, row[k]+1, row[k+1]+1)
		}
	}
	return row[len(b)]
}

// clues is what was found in a title.
type clues struct {
	title    int
	filed    []int
	people   []string
	votes    map[int]float64 // of the AI about the dialogue, by episode
	problems []string
}

// score tells how well an episode fits.
func (c clues) score(people cast, episode int) float64 {
	sum := dialogueWeight * c.votes[episode]
	if !slices.ContainsFunc(c.filed, people.covers) {
		return sum
	}
	for _, p := range c.people {
		if people.roles[p][episode] != "" {
			sum += people.weight(p)
		}
	}
	return sum
}

// judge compares the clues of all titles of a disc.
func judge(all []clues, people cast) (out []Check) {
	// An episode that is certainly one title can't be another one, so the
	// second round looks only at the rest.
	claimed := map[int]bool{}
	sure := map[int]int{}
	for _, c := range all {
		if e, ahead := c.best(people, nil); ahead >= enough {
			sure[c.title] = e
		}
	}
	for _, e := range sure {
		claimed[e] = true
	}
	for _, c := range all {
		check := Check{Title: c.title, Episodes: c.filed, Result: Unclear}
		e, ok := sure[c.title]
		if !ok {
			var ahead float64
			e, ahead = c.best(people, claimed)
			ok = ahead >= enough
		}
		switch {
		case !ok:
			check.Why = c.doubts(people)
		case slices.Contains(c.filed, e):
			check.Result, check.Why = Confirmed, c.reasons(people, e)
		default:
			check.Result, check.Looks, check.Why = Contradicted, e, c.reasons(people, e)
		}
		out = append(out, check)
	}
	return out
}

// best returns the episode that fits best, and how far it is ahead: of all that
// are not filed as this title if it is, otherwise of those that are.
func (c clues) best(people cast, claimed map[int]bool) (episode int, ahead float64) {
	filed, other, in, out := 0, 0, 0.0, 0.0
	for _, e := range people.episodes {
		s := c.score(people, e)
		switch {
		case slices.Contains(c.filed, e):
			if filed == 0 || s > in {
				filed, in = e, s
			}
		case claimed[e]:
		case s > out:
			other, out = e, s
		}
	}
	if out > in {
		return other, out - in
	}
	return filed, in - out
}

// reasons lists what speaks for an episode.
func (c clues) reasons(people cast, episode int) (why []string) {
	if v := c.votes[episode]; v > 0 {
		s := "dialogue"
		if v < 1 {
			s += fmt.Sprintf(" (%.0f%%)", v*100)
		}
		why = append(why, s)
	}
	if !slices.ContainsFunc(c.filed, people.covers) {
		return why
	}
	count := map[string]int{}
	for _, p := range c.people {
		if role := people.roles[p][episode]; role != "" && people.weight(p) > 0 {
			count[role]++
		}
	}
	var parts []string
	for _, role := range []string{"director", "writer", "crew", "guest star"} {
		switch n := count[role]; {
		case n == 0:
		case n == 1 || role == "crew":
			parts = append(parts, role)
		default:
			parts = append(parts, fmt.Sprintf("%d %ss", n, role))
		}
	}
	if len(parts) > 0 {
		why = append(why, "credits ("+strings.Join(parts, ", ")+")")
	}
	return why
}

// doubts tells why there is no result.
func (c clues) doubts(people cast) []string {
	why := slices.Clone(c.problems)
	for _, e := range slices.SortedFunc(maps.Keys(c.votes), func(a, b int) int {
		return cmp.Or(cmp.Compare(c.votes[b], c.votes[a]), cmp.Compare(a, b))
	}) {
		why = append(why, fmt.Sprintf("dialogue like episode %d (%.0f%%)", e, c.votes[e]*100))
	}
	if !slices.ContainsFunc(c.filed, people.covers) {
		return append(why, "TMDB has hardly any credits of the episode")
	}
	fits := map[int]float64{}
	credits := c
	credits.votes = nil
	for _, e := range people.episodes {
		fits[e] = credits.score(people, e)
	}
	best := slices.MaxFunc(people.episodes, func(a, b int) int { return cmp.Compare(fits[a], fits[b]) })
	if fits[best] == 0 {
		return append(why, "no telling names in the credits")
	}
	var like []string
	for _, e := range people.episodes {
		if fits[best]-fits[e] < enough && fits[e] > 0 {
			like = append(like, fmt.Sprint(e))
		}
	}
	return append(why, "credits like episode "+strings.Join(like, " or "))
}
