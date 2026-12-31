// Package triage compares what the user says about a disc with the recording, to
// tell whether a problem is probably one of doener, or of a database, the setup or the
// disc. It is a hint for whoever reads the report, never a reason not to write one.
package triage

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/makemkv"
	"github.com/sstark/doener/internal/record"
	"github.com/sstark/doener/internal/tmdb"
)

// Kinds of problems
const (
	Title    = "wrong title"
	Episodes = "wrong episodes"
	Asked    = "not identified"
	Kind     = "audiobook or music"
	Rip      = "ripping failed"
	Encode   = "encoding or filing failed"
	Other    = "something else"
)

// Expected is what the user says.
type Expected struct {
	Problem string `json:"problem"`
	Text    string `json:"text,omitempty"` // in the user's words

	Type    string `json:"type,omitempty"` // movie, tv or music
	TMDBID  int    `json:"tmdb_id,omitempty"`
	Release string `json:"release_id,omitempty"`
	Group   string `json:"group_id,omitempty"` // of the release
	Name    string `json:"name,omitempty"`     // of the work, according to the database
	// The user didn't find it in the database, or doesn't know what it is.
	NoEntry bool `json:"no_entry,omitempty"`
	Unknown bool `json:"unknown,omitempty"`

	// Only for Kind: what it should have been, otherwise music.
	Audiobook bool `json:"audiobook,omitempty"`

	Season   int           `json:"season,omitempty"`
	Episodes map[int][]int `json:"episodes,omitempty"` // by title
}

// Link leads to the entry in the database.
func (x Expected) Link() string {
	switch {
	case x.TMDBID != 0:
		return fmt.Sprintf("https://www.themoviedb.org/%s/%d", x.Type, x.TMDBID)
	case x.Release != "":
		return "https://musicbrainz.org/release/" + x.Release
	case x.Group != "":
		return "https://musicbrainz.org/release-group/" + x.Group
	}
	return ""
}

func (x Expected) work() bool { return x.TMDBID != 0 || x.Release != "" || x.Group != "" }

// Where the cause probably is
const (
	Doener   = "doener"
	Database = "a database"
	Setup    = "the setup"
	Disc     = "the disc or MakeMKV"
	Intended = "none, this is intended"
	Unclear  = "unclear"
)

// Finding is the result.
type Finding struct {
	Whose string
	Why   string
	Notes []string // further things that may matter
}

// entry is a line of record.Identify.
type entry struct {
	Job      *job.Job      `json:"job"`
	Related  []*job.Job    `json:"related"`
	Identity *job.Identity `json:"identity"`
	Question *job.Question `json:"question"`
	Error    string        `json:"error"`
}

type evidence struct {
	job      *job.Job
	x        Expected
	entries  []entry
	requests []record.Exchange
	dir      string
}

// Judge looks at the recording in dir.
func Judge(j *job.Job, dir string, x Expected) Finding {
	e := evidence{job: j, x: x, dir: dir, entries: record.Read[entry](dir, record.Identify), requests: record.Read[record.Exchange](dir, record.HTTP)}
	var f Finding
	switch x.Problem {
	case Title, Asked:
		f = e.title()
	case Episodes:
		f = e.episodes()
	case Kind:
		f = e.kind()
	case Rip:
		f = e.rip()
	case Encode:
		f = e.encode()
	default:
		f = Finding{Whose: Unclear, Why: "nothing to compare"}
	}
	f.Notes = append(f.Notes, e.failedRequests()...)
	if damage := e.damage(); len(damage) > 0 && x.Problem != Rip {
		f.Notes = append(f.Notes, fmt.Sprintf("the disc has read errors (%d messages)", len(damage)))
	}
	return f
}

// automatic returns the last identification that was not told what it is. One
// that failed, e.g. without network, only counts if there is no other.
func (e evidence) automatic() *entry {
	var failed *entry
	for i := range slices.Backward(e.entries) {
		n := &e.entries[i]
		switch {
		case n.Job == nil || e.x.told(n.Job.Decision):
		case n.Error == "":
			return n
		case failed == nil:
			failed = n
		}
	}
	return failed
}

// told reports whether a decision of the user already answers what x is about.
func (x Expected) told(d job.Decision) bool {
	switch x.Problem {
	case Episodes:
		return d.Episodes != nil
	case Kind:
		return d.Audiobook != nil
	}
	return !reflect.DeepEqual(d, job.Decision{Add: d.Add, Audiobook: d.Audiobook})
}

// choice returns the index of the right answer to a question, or -1.
func (x Expected) choice(q *job.Question) int {
	return slices.IndexFunc(q.Choices, func(c job.Choice) bool {
		if x.Problem == Episodes {
			return len(x.Episodes) > 0 && sameEpisodes(c.Decision.Episodes, x.Episodes)
		}
		return x.TMDBID != 0 && c.Decision.TMDBID == x.TMDBID && c.Decision.Type == x.Type || x.Release != "" && c.Decision.ReleaseID == x.Release
	})
}

// Verdict is how a result compares with what the user expects.
type Verdict string

const (
	Right   Verdict = "right"
	Offered Verdict = "it asks, and the right answer is among the choices"
	Wrong   Verdict = "wrong"
	NoIdea  Verdict = "" // the user didn't say, or has already told doener
)

// Check compares the result for a job with what is expected.
func (x Expected) Check(d job.Decision, id *job.Identity, q *job.Question) Verdict {
	if x.told(d) || x.Unknown {
		return NoIdea
	}
	right := false
	switch x.Problem {
	case Title, Asked:
		if !x.NoEntry && !x.work() {
			return NoIdea
		}
		right = x.NoEntry && id == nil || id != nil && !x.NoEntry && x.same(id)
	case Episodes:
		if len(x.Episodes) == 0 {
			return NoIdea
		}
		right = id != nil && id.Type == "tv" && (x.TMDBID == 0 || id.TMDBID == x.TMDBID) && id.Season == x.Season && sameEpisodes(itemEpisodes(id), x.Episodes)
	case Kind:
		if id == nil || id.Album == nil { // it has to know the album first
			return NoIdea
		}
		right = id.Album.Audiobook == x.Audiobook
	default:
		return NoIdea
	}
	switch {
	case right:
		return Right
	case q != nil && x.choice(q) >= 0:
		return Offered
	}
	return Wrong
}

func kindName(book bool) string {
	if book {
		return "an audiobook"
	}
	return "music"
}

func (e evidence) kind() Finding {
	n := e.automatic()
	if n == nil || n.Identity == nil || n.Identity.Album == nil {
		return Finding{Whose: Unclear, Why: "there is no recording of how doener has decided that by itself"}
	}
	id := n.Identity
	a := id.Album
	took := kindName(a.Audiobook)
	if a.Audiobook == e.x.Audiobook {
		return Finding{Whose: Unclear, Why: "by itself, doener took it for " + took + ", as the user expects"}
	}
	if slices.ContainsFunc(n.Related, func(o *job.Job) bool {
		return o.Identity != nil && o.Identity.Album != nil && o.Identity.Album.Audiobook == a.Audiobook &&
			(a.ReleaseID == "" || o.Identity.Album.ReleaseID == a.ReleaseID)
	}) {
		return Finding{Whose: Intended, Why: "it took it for " + took + " like another disc of the same album"}
	}
	if a.ReleaseID != "" {
		return Finding{Whose: Database, Why: "it took it for " + took + " because of the type of the album in MusicBrainz"}
	}
	return Finding{Whose: Doener, Why: "it took it for " + took + " because of the genre, title and artist (" + id.Source + ")"}
}

func (e evidence) title() Finding {
	n := e.automatic()
	x := e.x
	switch {
	case n == nil:
		return Finding{Whose: Unclear, Why: "there is no recording of an identification without the user's help"}
	case n.Error != "":
		return Finding{Whose: Setup, Why: "the identification could not be completed: " + n.Error}
	case n.Question != nil && strings.Contains(n.Question.Text, "no TMDB key"):
		return Finding{Whose: Setup, Why: "there is no TMDB key"}
	case x.NoEntry:
		if n.Identity != nil {
			return Finding{Whose: Doener, Why: "the user didn't find it in the database, but instead of asking, doener took it for " +
				name(n.Identity) + " (" + n.Identity.Source + ")"}
		}
		return Finding{Whose: Database, Why: "the user didn't find it there, so doener can't know it"}
	case !x.work():
		return Finding{Whose: Unclear, Why: "the user doesn't know the right entry"}
	}
	if id := n.Identity; id != nil {
		if x.same(id) {
			return Finding{Whose: Unclear, Why: "by itself, doener came to what the user expects: " + name(id) + " (" + id.Source + ")"}
		}
		if id.Album != nil && x.Group != "" && id.Album.GroupID == x.Group {
			return Finding{Whose: Intended, Why: "it is the right album, but another edition of it; musicbrainz.countries may help"}
		}
		// These sources know the very disc.
		if id.Source == "TheDiscDB" || id.Source == "disc ID" {
			db := map[string]string{"TheDiscDB": "TheDiscDB", "disc ID": "MusicBrainz"}[id.Source]
			return Finding{Whose: Database, Why: db + " has this disc as " + name(id)}
		}
		return Finding{Whose: Doener, Why: fmt.Sprintf("it took the disc for %s (%s); %s", name(id), id.Source, e.searched())}
	}
	if q := n.Question; q != nil {
		if i := x.choice(q); i >= 0 {
			return Finding{Whose: Intended, Why: fmt.Sprintf("the right answer was number %d of %d", i+1, len(q.Choices))}
		}
	}
	return Finding{Whose: Doener, Why: "it asked, but the right answer was not among the choices; " + e.searched()}
}

func (x Expected) same(id *job.Identity) bool {
	if id.Album != nil {
		return x.Release != "" && id.Album.ReleaseID == x.Release || x.Release == "" && x.Group != "" && id.Album.GroupID == x.Group
	}
	return x.TMDBID != 0 && id.TMDBID == x.TMDBID && id.Type == x.Type
}

func name(id *job.Identity) string { return (&job.Job{Identity: id}).Name() }

// searched tells whether the right entry was among the results.
func (e evidence) searched() string {
	var missed []string
	music := e.x.Type == "music"
	for _, r := range e.requests {
		u, err := url.Parse(r.URL)
		if err != nil || r.Status != 200 {
			continue
		}
		switch {
		case music:
			id := cmp.Or(e.x.Release, e.x.Group)
			// The details are fetched for a hit, or for the user's answer.
			if strings.Contains(u.Path, "/release/") || !strings.Contains(u.Path, "/release") && !strings.Contains(u.Path, "/discid/") {
				continue
			}
			what := "the search for " + strconv.Quote(u.Query().Get("query"))
			if strings.Contains(u.Path, "/discid/") {
				what = "the lookup of the disc ID"
			} else if u.Query().Has("recording") {
				what = "the lookup of the sound"
			}
			if strings.Contains(r.Response, id) {
				return what + " had found the right one"
			}
			missed = append(missed, what)
		case strings.HasSuffix(u.Path, "/search/movie") || strings.HasSuffix(u.Path, "/search/tv"):
			kind := u.Path[strings.LastIndex(u.Path, "/")+1:]
			var res struct {
				Results []struct {
					ID int `json:"id"`
				} `json:"results"`
			}
			if json.Unmarshal([]byte(r.Response), &res) != nil {
				continue
			}
			what := fmt.Sprintf("the search for %s %q", kind, u.Query().Get("query"))
			if kind == e.x.Type {
				for i, w := range res.Results {
					if w.ID == e.x.TMDBID {
						return fmt.Sprintf("%s had the right one at position %d of %d", what, i+1, len(res.Results))
					}
				}
			}
			missed = append(missed, fmt.Sprintf("%s (%d results)", what, len(res.Results)))
		}
	}
	if len(missed) == 0 {
		return "no search is recorded"
	}
	slices.Sort(missed)
	return "the right one was not found by " + strings.Join(slices.Compact(missed), ", ")
}

func (e evidence) episodes() Finding {
	n := e.automatic()
	x := e.x
	switch {
	case n == nil:
		return Finding{Whose: Unclear, Why: "there is no recording of an identification without the user's help"}
	case n.Error != "":
		return Finding{Whose: Setup, Why: "the identification could not be completed: " + n.Error}
	case len(x.Episodes) == 0:
		return Finding{Whose: Unclear, Why: "the user doesn't know the right episodes"}
	}
	var notes []string
	if off := e.runtimesOff(n.Job); off != "" {
		notes = append(notes, off)
	}
	if id := n.Identity; id != nil {
		switch {
		case id.Type != "tv" || x.TMDBID != 0 && id.TMDBID != x.TMDBID:
			return Finding{Whose: Doener, Why: "it took the disc for " + name(id) + ", which is another title", Notes: notes}
		case id.Season == x.Season && sameEpisodes(itemEpisodes(id), x.Episodes):
			return Finding{Whose: Unclear, Why: "by itself, doener came to the episodes that the user expects (" + id.Source + ")", Notes: notes}
		case id.Source == "TheDiscDB":
			return Finding{Whose: Database, Why: "TheDiscDB has this disc with other episodes", Notes: notes}
		}
		return Finding{Whose: Doener, Why: fmt.Sprintf("it decided for season %d, %s (%s)", id.Season, cmp.Or(id.Episodes(), "no episodes"), id.Source), Notes: notes}
	}
	if q := n.Question; q != nil && q.Kind == job.AskEpisodes {
		if i := x.choice(q); i >= 0 {
			return Finding{Whose: Intended, Why: fmt.Sprintf("the right answer was number %d of %d", i+1, len(q.Choices)), Notes: notes}
		}
		return Finding{Whose: Doener, Why: "it asked, but its proposals were wrong", Notes: notes}
	}
	return Finding{Whose: Unclear, Why: "doener did not get as far as the episodes", Notes: notes}
}

func itemEpisodes(id *job.Identity) map[int][]int {
	m := map[int][]int{}
	for t, item := range id.Items {
		if item.Role == job.RoleEpisode {
			m[t] = item.Episodes
		}
	}
	return m
}

// sameEpisodes ignores extras and what is left out.
func sameEpisodes(a, b map[int][]int) bool {
	only := func(m map[int][]int) map[int][]int {
		out := map[int][]int{}
		for t, nums := range m {
			if len(nums) > 0 && nums[0] != job.LeaveOut {
				out[t] = nums
			}
		}
		return out
	}
	return reflect.DeepEqual(only(a), only(b))
}

// runtimesOff compares the right episodes with their running times in TMDB. If
// those are wrong, doener was misled.
func (e evidence) runtimesOff(j *job.Job) string {
	runtimes := map[int]int{}
	for _, r := range e.requests {
		u, err := url.Parse(r.URL)
		if err != nil || r.Status != 200 || !strings.HasSuffix(u.Path, fmt.Sprintf("/season/%d", e.x.Season)) ||
			e.x.TMDBID != 0 && !strings.Contains(u.Path, fmt.Sprintf("/tv/%d/", e.x.TMDBID)) {
			continue
		}
		var res struct {
			Episodes []tmdb.Episode `json:"episodes"`
		}
		if json.Unmarshal([]byte(r.Response), &res) == nil {
			for _, ep := range res.Episodes {
				runtimes[ep.Number] = ep.Runtime
			}
		}
	}
	if len(runtimes) == 0 {
		return ""
	}
	var off []string
	for _, f := range j.Files {
		sum, known := 0, len(e.x.Episodes[f.Title]) > 0
		for _, n := range e.x.Episodes[f.Title] {
			sum += runtimes[n]
			known = known && runtimes[n] > 0
		}
		if minutes := f.Seconds / 60; known && math.Abs(minutes-float64(sum)) > 0.2*float64(sum) {
			off = append(off, fmt.Sprintf("title %d has %.0f minutes instead of %d", f.Title, minutes, sum))
		}
	}
	if len(off) == 0 {
		return ""
	}
	return "the running times in TMDB don't fit the right episodes, so TMDB may be wrong: " + strings.Join(off, ", ")
}

// damage returns the messages of MakeMKV about read errors.
func (e evidence) damage() []string {
	b, err := os.ReadFile(filepath.Join(e.dir, record.MakeMKV))
	if err != nil {
		return nil
	}
	return makemkv.Damage(slices.DeleteFunc(strings.Split(string(b), "\n"), func(l string) bool { return !strings.HasPrefix(l, "MSG:") }))
}

var readWarning = regexp.MustCompile(`read errors|can't be read`)

func (e evidence) rip() Finding {
	if strings.Contains(e.job.Error, makemkv.ErrLicense.Error()) {
		return Finding{Whose: Disc, Why: e.job.Error}
	}
	if damage := e.damage(); len(damage) > 0 {
		return Finding{Whose: Disc, Why: fmt.Sprintf("the disc has read errors (%d messages)", len(damage))}
	}
	if i := slices.IndexFunc(e.job.Warnings, readWarning.MatchString); i >= 0 { // audio CDs
		return Finding{Whose: Disc, Why: e.job.Warnings[i]}
	}
	return Finding{Whose: Unclear, Why: "there are no read errors; doener says: " + cmp.Or(e.job.Error, strings.Join(e.job.Warnings, "; "), "nothing unusual")}
}

func (e evidence) encode() Finding {
	type failure struct {
		Command string `json:"command"`
		Error   string `json:"error"`
	}
	if all := record.Read[failure](e.dir, record.Tools); len(all) > 0 {
		last := all[len(all)-1]
		return Finding{Whose: Unclear, Why: fmt.Sprintf("%s failed (%s), see %s", filepath.Base(last.Command), last.Error, record.Tools)}
	}
	return Finding{Whose: Unclear, Why: "no program failed; doener says: " + cmp.Or(e.job.Error, "nothing unusual")}
}

// failedRequests has one line for each service that didn't answer properly.
func (e evidence) failedRequests() (out []string) {
	total, failed, last := map[string]int{}, map[string]int{}, map[string]string{}
	for _, r := range e.requests {
		u, err := url.Parse(r.URL)
		if err != nil {
			continue
		}
		total[u.Host]++
		if r.Error != "" || r.Status >= 400 && r.Status != 404 { // which only means that there is nothing
			failed[u.Host]++
			last[u.Host] = cmp.Or(r.Error, fmt.Sprint("status ", r.Status))
		}
	}
	for host, n := range failed {
		out = append(out, fmt.Sprintf("%s: %d of %d requests failed, the last with: %s", host, n, total[host], last[host]))
	}
	slices.Sort(out)
	return out
}

// Summary is the beginning of an issue.
func Summary(j *job.Job, x Expected, f Finding, version string) string {
	var b strings.Builder
	line := func(what, text string) {
		if text != "" {
			fmt.Fprintf(&b, "%-10s %s\n", what+":", text)
		}
	}
	line("Problem", x.Problem)
	line("In words", x.Text)
	line("Disc", fmt.Sprintf("%s, label %q, name %q", cmp.Or(j.DiscType, string(j.Kind)), j.Label, j.DiscName))
	now := string(j.State)
	if j.Identity != nil {
		now = fmt.Sprintf("%s (%s), %s", j.Name(), j.Identity.Source, j.State)
		if a := j.Identity.Album; a != nil && a.Audiobook {
			now += ", audiobook"
		}
	}
	line("Now", now)
	switch {
	case x.Problem == Kind:
		line("Expected", kindName(x.Audiobook))
	case x.NoEntry:
		line("Expected", "not in the database")
	case x.work():
		line("Expected", strings.TrimSpace(x.Name+" "+x.Link()))
	case x.Unknown:
		line("Expected", "the user doesn't know")
	}
	if len(x.Episodes) > 0 {
		var parts []string
		for t, nums := range x.Episodes {
			if len(nums) > 0 && nums[0] != job.LeaveOut {
				parts = append(parts, fmt.Sprintf("title %d = %s", t, strings.Trim(strings.ReplaceAll(fmt.Sprint(nums), " ", "+"), "[]")))
			}
		}
		slices.Sort(parts)
		line("Episodes", fmt.Sprintf("season %d: %s", x.Season, strings.Join(parts, ", ")))
	}
	line("Cause", f.Whose+": "+f.Why)
	for _, n := range f.Notes {
		line("Note", n)
	}
	line("Version", "doener "+version)
	return b.String()
}
