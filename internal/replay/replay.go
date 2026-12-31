// Package replay repeats what doener did with a disc from a bug report, with the
// code as it is now, but without the disc. It selects the titles and identifies the
// disc again, and tells how the rip would have been commented on.
//
// Requests to services are answered from the recording. Neither the library nor
// the jobs on this computer are touched, and no programs are started.
package replay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/sstark/doener/internal/acoustid"
	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/engine"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/kernlog"
	"github.com/sstark/doener/internal/makemkv"
	"github.com/sstark/doener/internal/pulse"
	"github.com/sstark/doener/internal/record"
	"github.com/sstark/doener/internal/tmdb"
	"github.com/sstark/doener/internal/triage"
)

// Options of a replay.
type Options struct {
	// Live asks the real services for what is not in the recording, with the keys
	// and addresses of this configuration. nil = don't.
	Live *config.Config
}

// Problems that Run ends with
var (
	ErrWrong      = errors.New("the result is still not what the user expects")
	ErrIncomplete = errors.New("the replay is incomplete, because something is not in the recording")
)

type runner struct {
	*Report
	Options
	out        io.Writer
	expected   triage.Expected
	incomplete bool
	cds        map[string]*cd // by directory
	verdict    triage.Verdict
}

// Run replays a report and describes it on out.
func Run(ctx context.Context, r *Report, out io.Writer, o Options) error {
	x := &runner{Report: r, Options: o, out: out, cds: map[string]*cd{}}
	if b := r.files["expected.json"]; b != nil {
		if err := json.Unmarshal(b, &x.expected); err != nil {
			return fmt.Errorf("expected.json: %w", err)
		}
	}
	x.printf("%s", r.files["summary.txt"])
	for _, dir := range r.recordings() {
		if err := x.titles(ctx, dir); err != nil {
			return err
		}
		x.cd(dir)
		x.rip(dir)
		if err := x.identify(ctx, dir); err != nil {
			return err
		}
	}
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case x.incomplete:
		return ErrIncomplete
	case x.verdict == triage.Wrong, x.verdict == triage.Offered && x.expected.Problem == triage.Asked:
		return ErrWrong
	}
	return nil
}

func (x *runner) printf(format string, args ...any) { fmt.Fprintf(x.out, format, args...) }

// config returns the settings at a time: those that were saved last before it.
func (x *runner) config(dir string, at time.Time) (*config.Config, error) {
	var names []string
	for name := range x.files {
		if ok, _ := path.Match(path.Join(dir, "config-*.toml"), name); ok {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, errors.New("the report has no settings")
	}
	slices.Sort(names)
	best := names[0]
	for _, n := range names {
		// The time in the name is local, as is the one of the entries. A second is
		// lost by rounding down.
		if path.Base(n) <= "config-"+at.Format("20060102-150405")+".toml" {
			best = n
		}
	}
	c, err := config.FromPublic(string(x.files[best]))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", best, err)
	}
	return c, nil
}

var jobID = regexp.MustCompile(`^\d{6}-\d{4}(-\d+)?$`)

// engine returns an engine that knows nothing but the given jobs.
func (x *runner) engine(c *config.Config, tmp string, jobs []*job.Job) (*engine.Engine, error) {
	c.StateDir, c.StagingDir = filepath.Join(tmp, "state"), filepath.Join(tmp, "staging")
	c.Library.Movies, c.Library.Shows, c.Library.Music, c.Encode.OriginalDir = tmp, tmp, tmp, ""
	if c.Library.Audiobooks != "" { // otherwise they are music
		c.Library.Audiobooks = tmp
	}
	if x.Live != nil {
		// Never the addresses in the report: they would get the keys of this computer.
		l := x.Live
		for _, u := range []struct {
			to   *string
			from string
		}{{&c.TMDB.URL, l.TMDB.URL}, {&c.MusicBrainz.URL, l.MusicBrainz.URL}, {&c.MusicBrainz.CoverArtURL, l.MusicBrainz.CoverArtURL},
			{&c.GnuDB.URL, l.GnuDB.URL}, {&c.GnuDB.Email, l.GnuDB.Email}, {&c.AcoustID.URL, l.AcoustID.URL}, {&c.AI.URL, l.AI.URL},
			{&c.Identify.TheDiscDB, l.Identify.TheDiscDB}, {&c.Identify.Wikidata, l.Identify.Wikidata}} {
			if *u.to != "" { // what was turned off stays off
				*u.to = u.from
			}
		}
		c.AcoustID.UserKeyFile = l.AcoustID.UserKeyFile
	}
	s, err := job.Open(c.StateDir)
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		if j == nil || !jobID.MatchString(j.ID) { // it becomes a file name
			continue
		}
		b, err := json.Marshal(j)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(c.StateDir, "jobs", j.ID+".json"), b, 0o600); err != nil {
			return nil, err
		}
	}
	e, err := engine.New(c, s)
	if err != nil {
		return nil, err
	}
	// Whether there was a key matters, but it is not in the report. That of this
	// computer may be in the environment.
	key := c.TMDB.APIKey
	if key != "" && x.Live != nil {
		if key, err = x.Live.TMDB.Key(); err != nil {
			return nil, err
		}
	}
	e.ID.TMDB = tmdb.New(c.TMDB.URL, key, c.TMDB.Language)
	return e, nil
}

// answers prepares the answers for what happened between two times.
func (x *runner) answers(ctx context.Context, dir string, from, to time.Time) (context.Context, *answers) {
	return newAnswers(ctx, record.Decode[exchange](x.files[path.Join(dir, strings.TrimSuffix(record.HTTP, ".gz"))]),
		record.Decode[seen](x.files[path.Join(dir, record.Evidence)]), from, to, x.Live != nil)
}

// notes tells what was not in the recording.
func (x *runner) notes(a *answers) {
	for _, m := range a.missing {
		x.printf("  NOT IN THE RECORDING: %s\n", m)
	}
	if len(a.missing) > 0 {
		x.incomplete = true
		x.printf("  So the code does something else now. --live asks the real services.\n")
	}
	for _, n := range a.notes {
		x.printf("  note: %s\n", n)
	}
}

// titles selects the titles again.
func (x *runner) titles(ctx context.Context, dir string) error {
	type line struct {
		At  time.Time `json:"at"`
		TOC *job.TOC  `json:"toc"`
		engine.DiscRecord
	}
	lines := record.Decode[line](x.files[path.Join(dir, record.Disc)])
	disc := scanned(string(x.files[path.Join(dir, record.MakeMKV)]))
	if len(lines) == 0 || lines[0].TOC != nil || disc == nil {
		return nil
	}
	l := lines[0]
	c, err := x.config(dir, l.At)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "doener-replay-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	e, err := x.engine(c, tmp, nil)
	if err != nil {
		return err
	}
	ctx, a := x.answers(ctx, dir, time.Time{}, l.At)
	defer a.cancel()
	x.printf("\nTitles%s: %d on the disc\n", where(dir), len(disc.Titles))
	now, err := e.Select(ctx, disc, l.Earlier)
	if err != nil && len(a.missing) == 0 {
		return err
	}
	if err == nil {
		x.compare(selection(l.Selection), selection(now), "")
	}
	x.notes(a)
	return nil
}

func where(dir string) string {
	if dir == "." {
		return ""
	}
	return " of another attempt (" + dir + ")"
}

// scanned returns what MakeMKV said when it scanned the disc for the first time.
func scanned(text string) *makemkv.Disc {
	var info []string
	inside := false
	for l := range strings.Lines(text) {
		l = strings.TrimRight(l, "\n")
		if strings.HasPrefix(l, "# ") {
			if inside {
				break
			}
			inside = strings.Contains(l, " info dev:")
			continue
		}
		if inside {
			info = append(info, l)
		}
	}
	if d := makemkv.ParseInfo(info); len(d.Titles) > 0 {
		return d
	}
	return nil
}

func selection(s engine.Selection) string {
	text := "all titles"
	if s.Selected != nil {
		text = fmt.Sprintf("titles %s", list(s.Selected))
	}
	if len(s.Extras) > 0 {
		text += ", without extras " + list(s.Extras)
	}
	if len(s.Mixed) > 0 {
		text += ", without the movie mixed with extras " + list(s.Mixed)
	}
	if s.Guessed > 0 {
		text += fmt.Sprintf(", a guess out of %d playlists", s.Guessed)
	}
	if s.Reason != "" {
		text += " (" + s.Reason + ")"
	}
	return text
}

func list(n []int) string { return strings.Trim(strings.ReplaceAll(fmt.Sprint(n), " ", ", "), "[]") }

// compare prints one or two results. details tells what differs if that isn't visible.
func (x *runner) compare(then, now, details string) {
	indent := func(s string) string { return strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n             ") }
	x.printf("  recorded:  %s\n", indent(then))
	switch {
	case then == now && details == "":
		x.printf("  now:       the same\n")
	case then == now:
		x.printf("  now:       almost the same, but different in: %s\n", details)
	default:
		x.printf("  now:       DIFFERENT: %s\n", indent(now))
	}
}

// identify repeats each identification. They don't depend on each other: every
// entry has the job as it was, with the answers that the user had given.
func (x *runner) identify(ctx context.Context, dir string) error {
	type entry struct {
		At       time.Time     `json:"at"`
		Job      *job.Job      `json:"job"`
		Related  []*job.Job    `json:"related"`
		Identity *job.Identity `json:"identity"`
		Question *job.Question `json:"question"`
		Error    string        `json:"error"`
	}
	before := time.Time{}
	for i, n := range record.Decode[entry](x.files[path.Join(dir, record.Identify)]) {
		if n.Job == nil || n.Job.Kind == job.Music && n.Job.TOC == nil {
			continue
		}
		if err := x.identifyOnce(ctx, dir, before, n.At, n.Job, n.Related, func(c *config.Config, id *job.Identity, q *job.Question, err error) {
			after := ""
			if !reflect.DeepEqual(n.Job.Decision, job.Decision{}) {
				after = ", with answers of the user"
			}
			x.printf("\nIdentification %d%s%s\n", i+1, where(dir), after)
			failure := ""
			if err != nil {
				failure = err.Error()
			}
			x.compare(result(n.Identity, n.Question, n.Error), result(id, q, failure), differences(n.Identity, id, n.Question, q))
			if v := x.expected.Check(n.Job.Decision, id, q); v != triage.NoIdea && err == nil {
				x.printf("  expected:  %s\n", v)
				x.verdict = v
			}
		}); err != nil {
			return err
		}
		before = n.At
	}
	return nil
}

func (x *runner) identifyOnce(ctx context.Context, dir string, from, to time.Time, j *job.Job, related []*job.Job,
	done func(*config.Config, *job.Identity, *job.Question, error)) error {
	c, err := x.config(dir, to)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "doener-replay-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	e, err := x.engine(c, tmp, append(related, j))
	if err != nil {
		return err
	}
	ctx, a := x.answers(ctx, dir, from, to)
	defer a.cancel()
	if cd := x.cds[dir]; cd != nil && j.Kind == job.Music && same(j.TOC, cd.then.TOC) && same(j.CDText, cd.then.Text) {
		j.TOC, j.CDText = cd.now.TOC, cd.now.Text
	}
	j.Dir = filepath.Join(tmp, "files") // which doesn't exist
	e.ID.Evidence = a.evidence
	if e.ID.AcoustID != nil {
		e.ID.AcoustID.Fingerprint = func(_ context.Context, name string) (acoustid.Fingerprint, error) { return a.sound(name) }
	}
	id, q, err := e.ID.Identify(ctx, j)
	if len(a.missing) > 0 {
		err = errors.New("stopped")
	}
	done(c, id, q, err)
	x.notes(a)
	return nil
}

// result describes what came out.
func result(id *job.Identity, q *job.Question, failure string) string {
	if failure != "" {
		return "error: " + failure
	}
	var b strings.Builder
	if id != nil {
		fmt.Fprintf(&b, "%s (%s)", (&job.Job{Identity: id}).Name(), id.Source)
		if id.Album != nil && id.Album.Audiobook {
			fmt.Fprint(&b, ", audiobook")
		}
		fmt.Fprintln(&b)
		for _, t := range slices.Sorted(maps.Keys(id.Items)) {
			item := id.Items[t]
			if item.Role == job.RoleTrack {
				continue // there are many, and the album says it all
			}
			fmt.Fprintf(&b, "title %d: %s", t, item.Role)
			if len(item.Episodes) > 0 {
				fmt.Fprintf(&b, " %s", list(item.Episodes))
			}
			if item.Version != "" {
				fmt.Fprintf(&b, " %q", item.Version)
			}
			fmt.Fprintln(&b)
		}
	}
	if q != nil {
		fmt.Fprintf(&b, "asks: %s\n", q.Text)
		for i, c := range q.Choices {
			fmt.Fprintf(&b, "  %d) %s\n", i+1, c.Label)
		}
	}
	return b.String()
}

// differences lists the parts that are not equal.
func differences(id1, id2 *job.Identity, q1, q2 *job.Question) string {
	fields := func(v any) map[string]any {
		b, _ := json.Marshal(v)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		delete(m, "asked") // the time
		return m
	}
	var out []string
	for _, p := range []struct {
		what string
		a, b map[string]any
	}{{"identity", fields(id1), fields(id2)}, {"question", fields(q1), fields(q2)}} {
		all := maps.Clone(p.a)
		if all == nil {
			all = map[string]any{}
		}
		maps.Copy(all, p.b)
		for _, k := range slices.Sorted(maps.Keys(all)) {
			if !reflect.DeepEqual(p.a[k], p.b[k]) {
				out = append(out, p.what+"."+k)
			}
		}
	}
	return strings.Join(out, ", ")
}

var number = regexp.MustCompile(`[\d.–:]+`)

// rip repeats the comments on a rip, each time their kind changes.
func (x *runner) rip(dir string) {
	type line struct {
		At         time.Time           `json:"at"`
		Step       *pulse.Step         `json:"step"`
		Total      *int64              `json:"total"`
		File       string              `json:"file"`
		Size       int64               `json:"size"`
		Count      int                 `json:"count"`
		ReadErrors []kernlog.ReadError `json:"read_errors"`
		Errors     int                 `json:"errors"`
		Last       time.Time           `json:"last"`
	}
	const tick, longest = 5 * time.Second, 7 * 24 * time.Hour
	lines := record.Decode[line](x.files[path.Join(dir, record.Pulse)])
	for len(lines) > 0 {
		if lines[0].Step == nil {
			lines = lines[1:]
			continue
		}
		n := 1
		for n < len(lines) && lines[n].Step == nil {
			n++
		}
		step, rest := lines[0], lines[1:n]
		lines = lines[n:]
		if len(rest) == 0 || rest[len(rest)-1].At.Sub(step.At) > longest {
			continue
		}
		x.printf("\nRip%s: %s, %.1f GB, took %s\n", where(dir), step.Step.What, float64(step.Step.Total)/1e9, rest[len(rest)-1].At.Sub(step.At).Round(time.Second))
		o := pulse.NewObserver(*step.Step, step.At)
		var now line
		before := ""
		end := rest[len(rest)-1].At
		for t := step.At.Add(tick); !t.After(end.Add(tick)); t = t.Add(tick) {
			for len(rest) > 0 && !rest[0].At.After(t) {
				l := rest[0]
				rest = rest[1:]
				switch {
				case l.Total != nil:
					now = l
				case l.ReadErrors != nil:
					o.ReadErrors(l.ReadErrors)
				case l.Errors > 0:
					o.Rip.Errors, o.Rip.LastError = l.Errors, l.Last
				}
			}
			if now.Total == nil {
				continue
			}
			progress, _ := o.See(t, *now.Total, now.File, now.Size, now.Count)
			unusual := pulse.Unusual(&o.Rip, t)
			if kind := number.ReplaceAllString(strings.Join(unusual, "\n"), "#"); kind != before {
				before = kind
				x.printf("  %s  %s\n", t.Format("15:04:05"), progress)
				for _, l := range unusual {
					x.printf("            %s\n", l)
				}
			}
		}
	}
}
