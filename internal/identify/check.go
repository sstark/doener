package identify

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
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
	case len(Episodes(j)) == 0:
		return errors.New("there are no episodes")
	}
	return nil
}

// Episodes returns the titles that are episodes, in the order of the episodes.
func Episodes(j *job.Job) (files []job.File) {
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

// Seasons sorts jobs into those that belong to the same season of a show, in
// the order of the seasons and episodes. All have to be checkable.
func Seasons(jobs []*job.Job) (seasons [][]*job.Job) {
	jobs = slices.Clone(jobs)
	first := func(j *job.Job) int { return j.Identity.Items[Episodes(j)[0].Title].Episodes[0] }
	slices.SortStableFunc(jobs, func(a, b *job.Job) int {
		return cmp.Or(cmp.Compare(a.Identity.Title, b.Identity.Title), cmp.Compare(a.Identity.TMDBID, b.Identity.TMDBID),
			cmp.Compare(a.Identity.Season, b.Identity.Season), cmp.Compare(first(a), first(b)))
	})
	for _, j := range jobs {
		if n := len(seasons); n > 0 && sameSeason(seasons[n-1][0], j) {
			seasons[n-1] = append(seasons[n-1], j)
		} else {
			seasons = append(seasons, []*job.Job{j})
		}
	}
	return seasons
}

func sameSeason(a, b *job.Job) bool {
	return a.Identity.TMDBID == b.Identity.TMDBID && a.Identity.Season == b.Identity.Season
}

// closing is a title with the pictures of its closing credits.
type closing struct {
	job    *job.Job
	file   job.File
	path   string
	sheets [][]byte
	gone   error // there is no file
	err    error // the credits are not readable
}

// CheckEpisodes compares the episodes of jobs with their dialogue and credits.
// The jobs have to be of the same season, and there is one list for each. It
// changes nothing. progress is told what is being done.
func (x *Identifier) CheckEpisodes(ctx context.Context, jobs []*job.Job, progress func(string)) ([][]Check, error) {
	if len(jobs) == 0 {
		return nil, errors.New("there is nothing to check")
	}
	total := 0
	for _, j := range jobs {
		if err := Checkable(j); err != nil {
			return nil, err
		}
		if !sameSeason(jobs[0], j) {
			return nil, errors.New("these are different seasons")
		}
		total += len(Episodes(j))
	}
	// Tesseract alone is enough for most episodes.
	var noAI error
	if x.AI == nil {
		noAI = errors.New("no AI to look closer")
	} else if err := x.AI.Check(ctx); err != nil {
		noAI = fmt.Errorf("the AI is not available: %w", err)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if noAI != nil && !media.HasOCR() {
		if x.AI == nil {
			return nil, errors.New("this needs tesseract or a local AI, see [ai] in the configuration")
		}
		return nil, fmt.Errorf("%w, and tesseract is not installed", noAI)
	}
	id := jobs[0].Identity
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

	// While the AI reads the credits of a title, get those of the next one.
	ctx, cancel := context.WithCancel(ctx)
	titles := make(chan closing)
	go func() {
		defer close(titles)
		for _, j := range jobs {
			for _, f := range Episodes(j) {
				c := closing{job: j, file: f}
				if c.path, c.gone = whereabouts(j, f); c.gone == nil {
					c.sheets, c.err = media.ClosingCredits(ctx, c.path, tmp)
				}
				select {
				case titles <- c:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	defer func() { // before the directory is removed
		cancel()
		for range titles {
		}
	}()

	var seen []clues
	progress("reading the credits")
	for t := range titles {
		c := clues{title: t.file.Title, filed: t.job.Identity.Items[t.file.Title].Episodes}
		if t.gone != nil {
			c.problems = append(c.problems, t.gone.Error())
			seen = append(seen, c)
			continue
		}
		step := func(what string) {
			progress(fmt.Sprintf("%s, title %d (%d of %d): %s", t.job.ID, c.title, len(seen)+1, total, what))
		}
		step("reading the credits")
		sure, err := x.readCredits(ctx, &c, people, t, tmp, noAI == nil)
		if err != nil {
			return nil, err
		}
		if !sure && noAI != nil {
			c.problems = append(c.problems, noAI.Error())
		} else if !sure {
			if err := x.readDialogue(ctx, &c, id, eps, options, t.path, tmp, step); err != nil {
				return nil, err
			}
		}
		seen = append(seen, c)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var out [][]Check
	checks := judge(seen, people)
	for _, j := range jobs {
		n := len(Episodes(j))
		out = append(out, withLost(j, slices.Clone(checks[:n])))
		checks = checks[n:]
	}
	return out, nil
}

// readCredits looks for known names, until they are enough to confirm the
// episode, or all at the end clearly are those of another one. Most guest stars are at the end, on one or two of many pictures.
func (x *Identifier) readCredits(ctx context.Context, c *clues, people cast, t closing, tmp string, ai bool) (sure bool, err error) {
	var text strings.Builder
	read := func(sheets [][]byte, err error) (bool, error) {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err != nil {
			c.problems = append(c.problems, "credits not readable: "+err.Error())
			return false, nil
		}
		for _, s := range sheets {
			names, err := x.AI.Names(ctx, [][]byte{s})
			if err != nil {
				return false, err
			}
			text.WriteString(names + "\n")
			c.people = people.find(text.String())
			if e, ahead := c.best(people, nil); ahead >= enough && slices.Contains(c.filed, e) {
				return true, nil
			}
		}
		return false, nil
	}
	if !slices.ContainsFunc(c.filed, people.covers) {
		return false, nil // names wouldn't count
	}
	settled := func() bool {
		e, ahead := c.best(people, nil)
		// Or it is another episode, whatever the dialogue says.
		return ahead >= enough && slices.Contains(c.filed, e) || ahead >= enough+dialogueWeight
	}
	// The AI has to read only what this can't.
	ocr := func(sheets [][]byte) (bool, error) {
		for some := range slices.Chunk(sheets, 4) {
			names, err := media.OCR(ctx, some)
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			if err != nil {
				log.Print(err)
				if !ai {
					c.problems = append(c.problems, "credits not readable: "+err.Error())
				}
				return false, nil
			}
			text.WriteString(names + "\n")
			c.people = people.find(text.String())
			if e, ahead := c.best(people, nil); ahead >= enough && slices.Contains(c.filed, e) {
				return true, nil
			}
		}
		return settled(), nil
	}
	if t.err == nil && media.HasOCR() {
		if sure, err := ocr(t.sheets); sure || err != nil {
			return sure, err
		}
	}
	if !ai {
		sheets, err := media.OpeningCredits(ctx, t.path, tmp)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err = cmp.Or(t.err, err); err != nil {
			c.problems = append(c.problems, "credits not readable: "+err.Error())
		}
		return ocr(sheets)
	}
	if sure, err := read(t.sheets, t.err); sure || err != nil {
		return sure, err
	}
	if settled() {
		return true, nil
	}
	return read(media.OpeningCredits(ctx, t.path, tmp))
}

// readDialogue lets the AI compare the subtitles with the summaries.
func (x *Identifier) readDialogue(ctx context.Context, c *clues, id *job.Identity, eps []tmdb.Episode, options []string, path, tmp string, step func(string)) error {
	step("reading the subtitles")
	dialogue, err := x.dialogue(ctx, path, tmp)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, media.ErrNoSubtitles) || err == nil && dialogue == "":
		c.problems = append(c.problems, "no subtitles")
		return nil
	case err != nil:
		c.problems = append(c.problems, "subtitles not readable: "+err.Error())
		return nil
	}
	step("comparing the dialogue")
	v, err := x.AI.Choose(ctx, fmt.Sprintf("This is some of the dialogue of one episode of the TV show %q, season %d:\n\n%s\nWhich episode is it?",
		id.Title, id.Season, dialogue), options, nil)
	if err != nil {
		return err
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
	return nil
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

// judge compares the clues of all titles, which may be of several discs.
func judge(all []clues, people cast) (out []Check) {
	// An episode that is certainly one title can't be another one, so the
	// second round looks only at the rest.
	claimed := map[int]bool{}
	sure := map[int]int{} // by position, as every disc has a title 0
	for i, c := range all {
		if e, ahead := c.best(people, nil); ahead >= enough {
			sure[i] = e
		}
	}
	for _, e := range sure {
		claimed[e] = true
	}
	for i, c := range all {
		check := Check{Title: c.title, Episodes: c.filed, Result: Unclear}
		e, ok := sure[i]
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
	for _, role := range []string{"director", "writer", "guest star"} {
		switch n := count[role]; {
		case n == 0:
		case n == 1:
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
