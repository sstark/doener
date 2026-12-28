package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sstark/doener/internal/cdda"
	"github.com/sstark/doener/internal/discdb"
	"github.com/sstark/doener/internal/drive"
	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/makemkv"
	"github.com/sstark/doener/internal/media"
	"github.com/sstark/doener/internal/pulse"
	"github.com/sstark/doener/internal/spot"
	"github.com/sstark/doener/internal/udf"
)

// rip archives the disc in dev. It returns false if it should be tried again
// with the same disc, e.g. because MakeMKV needs a new key.
func (e *Engine) rip(ctx context.Context, dev string, m drive.Media) (finished bool) {
	log.Printf("%s: reading disc", dev)
	var err error
	if m == drive.Audio {
		err = e.ripCD(ctx, dev)
	} else {
		err = e.ripVideo(ctx, dev)
	}
	switch {
	case ctx.Err() != nil:
		return false
	case errors.Is(err, makemkv.ErrLicense):
		e.notify("error", "%v. Update it or renew the key; I'll try again every 10 minutes.", err)
		sleep(ctx, 10*time.Minute)
		return false
	case errors.Is(err, errRemoved):
		return false
	case err != nil:
		e.notify("error", "%s: %v", dev, err)
	}
	return true
}

var errRemoved = errors.New("disc was removed")

// duplicate checks for an earlier rip of the same disc.
func (e *Engine) duplicate(fingerprint string) bool {
	if e.Force || !e.Config.SkipDuplicates {
		return false
	}
	old, err := e.Store.Archived(fingerprint)
	if err != nil {
		log.Print(err)
	}
	if old == nil {
		return false
	}
	log.Printf("already archived: %s (job %s, %s)", old.Name(), old.ID, old.State)
	return true
}

// progress returns a function that stores and logs the progress now and then.
func (e *Engine) progress(id, what string) func(float64) {
	var saved time.Time
	logged := 0
	return func(p float64) {
		if time.Since(saved) < 5*time.Second {
			return
		}
		saved = time.Now()
		pct := int(p * 100)
		e.update(id, func(j *job.Job) { j.Progress = fmt.Sprintf("%s %d%%", what, pct) })
		if pct >= logged+10 {
			logged = pct / 10 * 10
			log.Printf("%s: %s %d%%", id, what, pct)
		}
	}
}

func (e *Engine) ripVideo(ctx context.Context, dev string) error {
	source := "dev:" + dev
	disc, err := e.MKV.Info(ctx, source)
	if errors.Is(err, makemkv.ErrLicense) || ctx.Err() != nil {
		return err
	}
	if err != nil {
		// Keep a trace of the unreadable disc.
		j := &job.Job{Kind: job.Video, State: job.Failed, Drive: dev, Label: "unreadable disc", Error: err.Error()}
		if err := e.Store.Create(j, e.Config.StagingDir); err != nil {
			return err
		}
		os.Remove(j.Dir)
		return err
	}
	earlier := e.wantsMore(disc) // the job that the disc was ripped for before
	if earlier == nil && e.duplicate(disc.Fingerprint()) {
		return nil
	}
	most := e.Config.MakeMKV.MaxPermutations
	var right []int
	reason := ""
	shuffled := disc.Shuffled()
	if most > 0 && shuffled > most && earlier == nil {
		log.Printf("%s has %d playlists with the same scenes in different order, asking TheDiscDB which one is right", cmp.Or(disc.Name, disc.Label), shuffled)
		if right, reason = e.rightTitles(ctx, disc); ctx.Err() != nil {
			return ctx.Err()
		}
	}
	selected, guessed := disc.Select(most, right)
	var extras, mixed []int
	if earlier != nil {
		if selected = earlier.LeftOut; earlier.Refetch {
			selected = earlier.Missing()
		}
	} else if !e.Config.Library.MovieExtras {
		selected, extras, mixed = withoutExtras(disc, selected)
	}
	var wanted []makemkv.Title
	var size int64
	for _, t := range disc.Titles {
		if selected == nil || slices.Contains(selected, t.ID) {
			wanted = append(wanted, t)
			size += t.Bytes
		}
	}
	// Is reading everything once faster than title by title?
	discSize := drive.Size(dev)
	backup := disc.Sources[dev]
	if !e.Config.MakeMKV.CopyFirst || !strings.Contains(disc.Type, "Blu-ray") || discSize == 0 || size < discSize/10*11 && len(selected) <= 3 {
		backup = ""
	}
	if free, err := e.free(); backup != "" && (err != nil || free < size+discSize+int64(e.Config.MinFreeGB)<<30) {
		log.Printf("%s: not enough space to copy the disc first", dev)
		backup = ""
	}
	if !e.waitForSpace(ctx, dev, size) {
		return cmp.Or(ctx.Err(), errRemoved)
	}

	j := &job.Job{Kind: job.Video, State: job.Ripping, Drive: dev, Label: disc.Label, DiscName: disc.Name,
		DiscType: disc.Type, Fingerprint: disc.Fingerprint()}
	j.LeftOut = extras
	j.Logf("%d titles, %.1f GB", len(wanted), float64(size)/1e9)
	if len(extras) > 0 {
		j.Logf("left out %d extras", len(extras))
	}
	for _, id := range mixed {
		j.Warnings = append(j.Warnings, fmt.Sprintf("title %d was left out: it seems to be the movie with extras cut in", id))
	}
	switch {
	case earlier == nil:
	case earlier.Refetch:
		j.Extras = earlier.Extras
		j.Partial = true
		j.Decision = missingDecision(earlier)
		j.Logf("these were missing in job %s", earlier.ID)
	default:
		j.Extras = true
		j.Decision = extrasDecision(earlier)
	}
	repeats := len(disc.Repeats())
	if repeats > 0 {
		j.Logf("left out %d titles that only repeat others", repeats)
	}
	if n := len(disc.Titles) - len(wanted) - repeats - len(extras) - len(mixed); n > 0 && earlier == nil {
		j.Logf("left out %d playlists with the same scenes in different order", n)
	}
	if err := e.Store.Create(j, e.Config.StagingDir); err != nil {
		return err
	}
	log.Printf("%s: ripping %s, %d titles, %.1f GB", j.ID, j.Name(), len(wanted), float64(size)/1e9)
	var files []job.File
	var warnings, problems, earlierProblems []string
	w := watched{id: j.ID, dev: dev, Step: pulse.Step{Bluray: strings.Contains(disc.Type, "Blu-ray"), DiscSize: discSize}}
	if backup != "" {
		files, warnings, problems, err = e.ripCopy(ctx, j, backup, w, wanted, size)
		if err != nil && ctx.Err() == nil && !errors.Is(err, makemkv.ErrLicense) {
			log.Printf("%s: %v. Ripping the titles directly.", j.ID, err)
			j = e.update(j.ID, func(j *job.Job) { j.Logf("%v; ripping directly", err) })
			backup = ""
			earlierProblems = problems
		}
	}
	if backup == "" {
		w.What, w.dir, w.Total, w.Titles = "ripping", j.Dir, size, wanted
		if earlier != nil && earlier.Refetch {
			w.Failed = makemkv.Unread(earlier.Warnings)
		}
		mkv, stop := e.follow(w)
		problems, err = mkv.Rip(ctx, source, j.Dir, selected)
		stop()
		files, warnings = collect(ctx, j.Dir, wanted)
	}
	if ctx.Err() != nil {
		e.abandon(j, "interrupted")
		return ctx.Err()
	}
	if errors.Is(err, makemkv.ErrLicense) {
		e.abandon(j, err.Error())
		return err
	}
	if gone := notRipped(wanted, files); len(gone) > 0 {
		e.update(j.ID, func(j *job.Job) { j.Gone = gone })
		if earlier != nil && earlier.Refetch {
			e.update(earlier.ID, func(old *job.Job) {
				old.Gone = slices.DeleteFunc(old.Gone, func(f job.File) bool {
					return slices.ContainsFunc(gone, func(g job.File) bool { return g.Title == f.Title })
				})
				old.Gone = append(old.Gone, gone...)
			})
		}
	}
	damage := makemkv.Damage(slices.Concat(earlierProblems, problems))
	where := ""
	if len(damage) > 0 {
		where = findDirt(dev, strings.Contains(disc.Type, "Blu-ray"), discSize, makemkv.Unread(damage))
	}
	if len(files) == 0 {
		msg := "nothing could be ripped"
		if len(problems) > 0 {
			msg += ": " + problems[len(problems)-1]
		} else if err != nil {
			msg += ": " + err.Error()
		}
		if where != "" {
			msg += "; " + where
		}
		e.abandon(j, msg)
		return fmt.Errorf("%s: %s", j.Name(), msg)
	}
	if len(warnings) == 0 {
		problems = damage // the others are not worth a warning
	}
	if len(damage) > 0 {
		// Even if the titles have the right length, they may not be intact.
		warnings = append(warnings, readErrors+cmp.Or(where, "there may be glitches"))
	}
	if len(warnings) > 0 {
		warnings = append(warnings, problems...)
	}
	if guessed > 0 && reason != "" {
		warnings = append([]string{fmt.Sprintf("the disc has %d playlists with the same scenes in different order, and only one is right. "+
			"%s, so only the first %d were ripped. Check that the scenes are not jumbled", guessed, reason, most)}, warnings...)
	}
	if earlier != nil && earlier.Refetch && e.complete(earlier.ID, j, files, warnings) {
		return nil
	}
	e.ripped(j.ID, files, warnings)
	if earlier != nil && !earlier.Refetch {
		e.update(earlier.ID, func(j *job.Job) { j.Extras, j.LeftOut = false, nil })
	}
	return nil
}

// complete moves the files of j, titles that were missing, to the earlier job, so
// that the episodes are identified with all titles of the disc, and drops j. It
// returns false if the earlier job is already published or being worked on: then
// j stays on its own.
func (e *Engine) complete(earlier string, j *job.Job, files []job.File, warnings []string) bool {
	errBusy := errors.New("busy")
	// The earlier job is parked as failed meanwhile. Nothing works on it then, and
	// its files are safe even if doener is interrupted here.
	old, err := e.Store.Update(earlier, func(old *job.Job) error {
		switch {
		case old.State == job.NeedsInput:
		case old.State == job.Failed && len(old.Files) > 0:
		case old.State == job.Prepared && !old.Publish && !e.Config.Library.AutoPublish:
		default:
			return errBusy
		}
		old.State, old.Question, old.Error = job.Failed, nil, "interrupted while titles were added"
		return nil
	})
	if errors.Is(err, errBusy) {
		e.update(earlier, func(old *job.Job) {
			old.Warnings = slices.DeleteFunc(old.Warnings, func(w string) bool {
				return slices.ContainsFunc(files, func(f job.File) bool { return w == job.MissingWarning(f.Title, f.DiscSeconds) })
			})
			old.Refetch = len(old.Missing()) > 0
		})
		return false
	}
	if err != nil {
		log.Print(err)
		return false
	}
	for _, f := range files {
		if err := os.Rename(abs(j, f.Name), abs(old, f.Name)); err != nil {
			e.abandon(j, err.Error())
			e.update(earlier, func(old *job.Job) { old.Error = err.Error() })
			return true
		}
	}
	merged := append(slices.Clone(old.Files), files...)
	slices.SortFunc(merged, func(a, b job.File) int { return cmp.Compare(a.Title, b.Title) })
	e.update(earlier, func(old *job.Job) {
		// What the new rip says about missing titles and read errors is more recent.
		missing := old.Missing()
		old.Warnings = slices.DeleteFunc(old.Warnings, func(w string) bool {
			n := titleOf(w)
			return n < 0 && (strings.HasPrefix(w, readErrors) || len(makemkv.Damage([]string{w})) > 0) || slices.Contains(missing, n)
		})
		old.Refetch, old.Error, old.Attempts, old.RetryAt = false, "", 0, time.Time{}
		old.Logf("got %d titles that were missing", len(files))
	})
	e.ripped(earlier, merged, warnings)
	if err := os.RemoveAll(j.Dir); err != nil {
		log.Print(err)
	}
	if err := e.Store.Delete(j.ID); err != nil {
		log.Print(err)
	}
	return true
}

// titleOf returns the title that a warning is about, or -1.
func titleOf(warning string) int {
	n := -1
	_, _ = fmt.Sscanf(warning, "title %d", &n)
	return n
}

// rightTitles asks TheDiscDB which titles are real, on a disc with many fake
// playlists. reason says why it can't tell, or is empty if it knows the movie
// or episodes.
func (e *Engine) rightTitles(ctx context.Context, disc *makemkv.Disc) (right []int, reason string) {
	if e.ID.Discs == nil {
		return nil, "TheDiscDB is turned off"
	}
	var titles []discdb.Title
	for _, t := range disc.Titles {
		titles = append(titles, discdb.Title{Bytes: t.Bytes, Seconds: t.Seconds, Source: t.Source})
	}
	d, err := e.ID.Discs.Lookup(ctx, titles)
	if err != nil {
		log.Print(err)
		return nil, "TheDiscDB could not be asked"
	}
	if d == nil {
		return nil, "TheDiscDB doesn't know the disc"
	}
	content := map[float64]bool{} // lengths
	for _, i := range d.Same {
		if t := d.Matches[i].Type; t == "MainMovie" || t == "Episode" {
			content[titles[i].Seconds] = true
		}
	}
	for _, i := range d.Same {
		// Some fakes are listed as "Other".
		if d.Matches[i].Type != "Other" || !content[titles[i].Seconds] {
			right = append(right, disc.Titles[i].ID)
		}
	}
	if len(content) == 0 {
		reason = "TheDiscDB doesn't say which"
	}
	return right, reason
}

// wantsMore returns the job whose missing titles or extras the user asked for, if
// this is its disc.
func (e *Engine) wantsMore(disc *makemkv.Disc) *job.Job {
	jobs, err := e.Store.List()
	if err != nil {
		log.Print(err)
	}
	for _, j := range jobs {
		if j.Fingerprint != disc.Fingerprint() {
			continue
		}
		if j.Refetch && len(j.Missing()) > 0 {
			return j
		}
		j.Refetch = false
		if j.Extras && len(j.LeftOut) > 0 && j.Identity != nil {
			return j
		}
	}
	return nil
}

// missingDecision says what is known about titles that an earlier job is missing.
func missingDecision(earlier *job.Job) job.Decision {
	id := earlier.Identity
	if id == nil {
		return job.Decision{}
	}
	d := job.Decision{Type: id.Type, TMDBID: id.TMDBID, Languages: id.Languages, Part: earlier.Decision.Part}
	if d.TMDBID == 0 {
		d.Title, d.Year = id.Title, id.Year
	}
	if id.Type == "tv" {
		d.Season = &id.Season
		// Alone, their place among the episodes can't be seen any more.
		if missing := earlier.Missing(); !slices.ContainsFunc(missing, func(t int) bool { _, ok := id.Absent[t]; return !ok }) {
			d.Episodes = maps.Clone(id.Absent)
		}
	}
	return d
}

// notRipped describes the titles that there are no files of.
func notRipped(wanted []makemkv.Title, files []job.File) (gone []job.File) {
	for _, t := range wanted {
		if slices.ContainsFunc(files, func(f job.File) bool { return f.Title == t.ID }) {
			continue
		}
		f := job.File{Title: t.ID, Seconds: t.Seconds, DiscSeconds: t.Seconds, DiscBytes: t.Bytes, Chapters: t.Chapters, Source: t.Source, Segments: t.Segments}
		for _, l := range t.Audio {
			f.Audio = append(f.Audio, job.Audio{Language: media.Language(l)})
		}
		gone = append(gone, f)
	}
	return gone
}

// extrasDecision says what the extras are that an earlier job left out.
func extrasDecision(earlier *job.Job) job.Decision {
	id := earlier.Identity
	d := job.Decision{Type: id.Type, TMDBID: id.TMDBID, Languages: id.Languages}
	if d.TMDBID == 0 {
		d.Title, d.Year = id.Title, id.Year
	}
	if id.Type == "tv" {
		d.Season, d.Episodes = &id.Season, map[int][]int{}
		for _, t := range earlier.LeftOut {
			d.Episodes[t] = []int{} // none
		}
	} else {
		bonus := identify.PartBonus
		d.Part = &bonus
	}
	return d
}

// withoutExtras reduces the selection to the movie, if the disc has one.
func withoutExtras(disc *makemkv.Disc, selected []int) (left, extras, mixed []int) {
	mixed = disc.WithClips()
	j := &job.Job{Label: disc.Label, DiscName: disc.Name}
	for _, t := range disc.Titles {
		if (selected == nil || slices.Contains(selected, t.ID)) && !slices.Contains(mixed, t.ID) {
			j.Files = append(j.Files, job.File{Title: t.ID, Seconds: t.Seconds})
			left = append(left, t.ID)
		}
	}
	if extras = identify.Extras(j); len(extras) == 0 {
		return selected, nil, nil
	}
	return slices.DeleteFunc(left, func(t int) bool { return slices.Contains(extras, t) }), extras, mixed
}

const readErrors = "the disc has read errors: "

// findDirt says where on the disc the given offsets in files are, or nothing if
// it can't find out.
func findDirt(dev string, bluray bool, size int64, unread map[string][]int64) string {
	if len(unread) == 0 || size == 0 {
		return ""
	}
	found := make(chan string, 1)
	go func() {
		f, err := os.Open(dev)
		if err != nil {
			log.Print(err)
			found <- ""
			return
		}
		defer f.Close()
		var rings []spot.Ring
		fs, err := udf.Open(f)
		if err == nil {
			for path, offsets := range unread {
				for _, offset := range offsets {
					pos, lerr := fs.Locate(path, offset)
					if lerr != nil {
						err = lerr
						break
					}
					rings = append(rings, spot.Video(bluray, size, pos))
				}
			}
		}
		if err != nil {
			log.Printf("%s: looking for the position of the read errors: %v", dev, err)
		}
		found <- spot.Describe(rings)
	}()
	select {
	case s := <-found:
		return s
	case <-time.After(time.Minute): // a bad disc can block for long
		return ""
	}
}

const copyDir = "disc"

// ripCopy copies the disc to the staging area and makes the titles from that.
// After an error nothing is left of it.
func (e *Engine) ripCopy(ctx context.Context, j *job.Job, source string, w watched, wanted []makemkv.Title, size int64) (files []job.File, warnings, problems []string, err error) {
	dir := filepath.Join(j.Dir, copyDir)
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			log.Print(err)
		}
		if err != nil {
			for _, p := range videos(j.Dir) {
				os.Remove(p)
			}
		}
	}()
	log.Printf("%s: titles share video, so the disc is copied first (%.1f GB)", j.ID, float64(w.DiscSize)/1e9)
	w.What, w.dir, w.Total = "reading disc", dir, w.DiscSize
	mkv, stop := e.follow(w)
	damage, err := mkv.Backup(ctx, source, dir)
	stop()
	if err != nil {
		return nil, nil, damage, err
	}
	local, err := e.MKV.Info(ctx, "file:"+dir)
	if err != nil {
		return nil, nil, damage, fmt.Errorf("the copy of the disc: %w", err)
	}
	// The copy should have the same titles, but better make sure.
	same, err := matchTitles(wanted, local.Titles)
	if err != nil {
		return nil, nil, damage, err
	}
	var ids []int
	wanted = slices.Clone(wanted)
	for i, t := range same {
		ids = append(ids, t.ID)
		wanted[i].Output = t.Output
	}
	if len(ids) == len(local.Titles) {
		ids = nil
	}
	mkv, stop = e.follow(watched{id: j.ID, dir: j.Dir, Step: pulse.Step{What: "saving titles", Total: size}})
	problems, err = mkv.Rip(ctx, "file:"+dir, j.Dir, ids)
	problems = append(damage, problems...)
	stop()
	if ctx.Err() != nil || errors.Is(err, makemkv.ErrLicense) {
		return nil, nil, problems, cmp.Or(ctx.Err(), err)
	}
	files, warnings = collect(ctx, j.Dir, wanted)
	if len(files) == 0 {
		return nil, nil, problems, errors.New("no titles could be made from the copy of the disc")
	}
	return files, warnings, problems, nil
}

// matchTitles finds the wanted titles among those of the copy, which may be in
// another order. Versions of a movie can have the same video and differ only in
// their tracks, so the best matches are taken first, for all titles.
func matchTitles(wanted, local []makemkv.Title) ([]makemkv.Title, error) {
	source := func(a, b makemkv.Title) bool { return a.Source != "" && a.Source == b.Source }
	tracks := func(a, b makemkv.Title) bool {
		return slices.Equal(a.Audio, b.Audio) && slices.Equal(a.Subtitles, b.Subtitles)
	}
	out := make([]makemkv.Title, len(wanted))
	found, used := make([]bool, len(wanted)), make([]bool, len(local))
	for _, alike := range []func(a, b makemkv.Title) bool{
		func(a, b makemkv.Title) bool { return source(a, b) && tracks(a, b) },
		source,
		tracks,
		func(a, b makemkv.Title) bool { return true },
	} {
		for i, w := range wanted {
			for k, t := range local {
				if !found[i] && !used[k] && t.Seconds == w.Seconds && t.Segments == w.Segments && t.Chapters == w.Chapters && alike(w, t) {
					out[i], found[i], used[k] = t, true, true
				}
			}
		}
	}
	if i := slices.Index(found, false); i >= 0 {
		return nil, fmt.Errorf("the copy of the disc has no title %d", wanted[i].ID)
	}
	return out, nil
}

func videos(dir string) []string {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.mkv"))
	return paths
}

// dirSize adds up the files in dir, without the copy of the disc.
func dirSize(dir string) (size int64) {
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
		case d.IsDir() && path != dir && d.Name() == copyDir:
			return fs.SkipDir
		case !d.IsDir():
			if info, err := d.Info(); err == nil {
				size += info.Size()
			}
		}
		return nil
	})
	return size
}

// ripped hands a job over to the queue.
func (e *Engine) ripped(id string, files []job.File, warnings []string) {
	j := e.update(id, func(j *job.Job) {
		j.State, j.Files, j.Progress, j.Rip = job.Ripped, files, "", nil
		j.Warnings = append(j.Warnings, warnings...)
		j.Logf("ripped %d files", len(files))
	})
	log.Printf("%s: %s is ripped", j.ID, j.Name())
	if len(warnings) > 0 {
		text := warnings[0]
		if i := slices.IndexFunc(warnings, func(w string) bool { return strings.HasPrefix(w, readErrors) }); i > 0 {
			text += "; " + warnings[i]
		}
		e.notify("error", "%s: ripped with problems: %s", j.Name(), text)
	}
}

var titleNumber = regexp.MustCompile(`t(\d+)\.mkv$`)

// collect matches the files with the titles and checks that they are complete.
func collect(ctx context.Context, dir string, wanted []makemkv.Title) (files []job.File, warnings []string) {
	found := map[int]bool{}
	for _, p := range videos(dir) {
		name := filepath.Base(p)
		i := slices.IndexFunc(wanted, func(t makemkv.Title) bool { return t.Output == name })
		if m := titleNumber.FindStringSubmatch(name); i < 0 && m != nil {
			n, _ := strconv.Atoi(m[1])
			i = slices.IndexFunc(wanted, func(t makemkv.Title) bool { return t.ID == n })
		}
		if i < 0 {
			warnings = append(warnings, "unexpected file "+name)
			continue
		}
		t := wanted[i]
		info, err := media.Probe(ctx, p)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("title %d is not readable", t.ID))
			continue
		}
		if info.Seconds == 0 {
			// MakeMKV writes the length last, so it was stopped before the end.
			// Without the file, the title counts as missing and can be ripped again.
			warnings = append(warnings, fmt.Sprintf("title %d was cut off", t.ID))
			continue
		}
		if info.Seconds < 0.97*t.Seconds-5 {
			warnings = append(warnings, fmt.Sprintf("title %d is incomplete: %.0f of %.0f seconds", t.ID, info.Seconds, t.Seconds))
		}
		// Depending on its settings, MakeMKV leaves out languages.
		for kind, langs := range map[string][]string{"audio": t.Audio, "subtitle": t.Subtitles} {
			have := info.Languages(kind)
			for _, l := range langs {
				if l = media.Language(l); l != "" && !have[l] {
					have[l] = true // once is enough
					warnings = append(warnings, fmt.Sprintf("title %d: %s language %s is missing; check the language settings of MakeMKV", t.ID, kind, l))
				}
			}
		}
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		found[t.ID] = true
		segments := t.Segments
		if t.Angle != "" {
			segments = "" // they don't tell the angles apart
		}
		files = append(files, job.File{Name: name, Title: t.ID, Seconds: info.Seconds, Size: st.Size(), Chapters: t.Chapters,
			DiscBytes: t.Bytes, DiscSeconds: t.Seconds, Audio: info.Audio(),
			Subtitles: slices.Sorted(maps.Keys(info.Languages("subtitle"))), Source: t.Source, Segments: segments})
	}
	for _, t := range wanted {
		if !found[t.ID] {
			warnings = append(warnings, job.MissingWarning(t.ID, t.Seconds))
		}
	}
	slices.SortFunc(files, func(a, b job.File) int { return cmp.Compare(a.Title, b.Title) })
	return files, warnings
}

func (e *Engine) ripCD(ctx context.Context, dev string) error {
	toc, tracks, err := cdda.ReadTOC(dev)
	if err != nil {
		return err
	}
	fingerprint := "cd:" + toc.DiscID
	if e.duplicate(fingerprint) {
		return nil
	}
	total := 0.0
	for _, t := range tracks {
		total += cdda.Seconds(toc, t)
	}
	hidden := cdda.Hidden(toc, tracks)
	total += hidden
	if !e.waitForSpace(ctx, dev, int64(total*176400*2)) { // WAV and FLAC
		return cmp.Or(ctx.Err(), errRemoved)
	}
	j := &job.Job{Kind: job.Music, State: job.Ripping, Drive: dev, DiscType: "Audio CD", TOC: toc, Fingerprint: fingerprint,
		Label: fmt.Sprintf("audio CD, %d tracks", len(tracks))}
	if titles, artists := drive.ReadCDText(dev); len(titles) > 0 {
		j.CDText = &job.CDText{Artist: artists[0], Title: titles[0], Titles: titles, Artists: artists}
		j.DiscName = strings.Trim(artists[0]+" - "+titles[0], " -")
	}
	if err := e.Store.Create(j, e.Config.StagingDir); err != nil {
		return err
	}
	log.Printf("%s: ripping %s, %.0f minutes", j.ID, j.Name(), total/60)
	progress := e.progress(j.ID, "ripping")
	var files []job.File
	var warnings []string
	var bad []spot.Ring
	done := 0.0
	for _, t := range tracks {
		name, warning, err := cdda.Rip(ctx, e.Config.CD.Command, dev, j.Dir, t, time.Duration(e.Config.CD.TrackMinutes)*time.Minute)
		if ctx.Err() != nil {
			e.abandon(j, "interrupted")
			return ctx.Err()
		}
		done += cdda.Seconds(toc, t)
		progress(done / total)
		if err != nil || warning != "" {
			from := toc.Offsets[t-toc.First]
			bad = append(bad, spot.CD(toc.Leadout, from, from+int(cdda.Seconds(toc, t)*75)))
		}
		if err != nil {
			warnings = append(warnings, err.Error())
			continue
		}
		if warning != "" {
			warnings = append(warnings, warning)
		}
		files = append(files, job.File{Name: name, Title: t, Seconds: cdda.Seconds(toc, t)})
	}
	if len(files) == 0 {
		e.abandon(j, "nothing could be ripped: "+warnings[0]+"; "+spot.Describe(bad))
		return errors.New(warnings[0])
	}
	if len(bad) > 0 {
		warnings = append(warnings, readErrors+spot.Describe(bad))
	}
	if hidden >= 1 {
		f, warning := e.ripHidden(ctx, dev, j.Dir, hidden)
		if ctx.Err() != nil {
			e.abandon(j, "interrupted")
			return ctx.Err()
		}
		if warning != "" {
			warnings = append(warnings, warning)
		}
		if f != nil {
			log.Printf("%s: found a hidden track before track 1, %.0f seconds", j.ID, hidden)
			files = append([]job.File{*f}, files...)
		}
	}
	e.ripped(j.ID, files, warnings)
	return nil
}

// ripHidden reads what lies before track 1. It returns nil if that is silence,
// or if the drive can't read it.
func (e *Engine) ripHidden(ctx context.Context, dev, dir string, seconds float64) (*job.File, string) {
	name, warning, err := cdda.Rip(ctx, e.Config.CD.Command, dev, dir, 0, time.Duration(e.Config.CD.TrackMinutes)*time.Minute)
	if err != nil {
		os.Remove(filepath.Join(dir, "track00.wav"))
		return nil, fmt.Sprintf("the %.0f seconds before track 1 can't be read, there may be a hidden track (%v)", seconds, err)
	}
	path := filepath.Join(dir, name)
	if silent, err := cdda.Silent(path); err != nil {
		return nil, err.Error()
	} else if silent {
		os.Remove(path)
		return nil, ""
	}
	return &job.File{Name: name, Title: 0, Seconds: seconds}, warning
}
