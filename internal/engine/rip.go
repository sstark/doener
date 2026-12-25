package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.home/seb/doener/internal/cdda"
	"git.home/seb/doener/internal/drive"
	"git.home/seb/doener/internal/job"
	"git.home/seb/doener/internal/makemkv"
	"git.home/seb/doener/internal/media"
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
	if e.duplicate(disc.Fingerprint()) {
		return nil
	}
	selected := disc.Select(e.Config.MakeMKV.MaxPermutations)
	var wanted []makemkv.Title
	var size int64
	for _, t := range disc.Titles {
		if selected == nil || slices.Contains(selected, t.ID) {
			wanted = append(wanted, t)
			size += t.Bytes
		}
	}
	if !e.waitForSpace(ctx, dev, size) {
		return cmp.Or(ctx.Err(), errRemoved)
	}

	j := &job.Job{Kind: job.Video, State: job.Ripping, Drive: dev, Label: disc.Label, DiscName: disc.Name,
		DiscType: disc.Type, Fingerprint: disc.Fingerprint()}
	j.Logf("%d titles, %.1f GB", len(wanted), float64(size)/1e9)
	if n := len(disc.Titles) - len(wanted); n > 0 {
		j.Warnings = append(j.Warnings, fmt.Sprintf("%d of %d titles were left out as look-alikes; check that the right version was ripped", n, len(disc.Titles)))
	}
	if err := e.Store.Create(j, e.Config.StagingDir); err != nil {
		return err
	}
	log.Printf("%s: ripping %s, %d titles, %.1f GB", j.ID, j.Name(), len(wanted), float64(size)/1e9)
	problems, err := e.MKV.Rip(ctx, source, j.Dir, selected, e.progress(j.ID, "ripping"))
	if ctx.Err() != nil {
		e.abandon(j, "interrupted")
		return ctx.Err()
	}
	if errors.Is(err, makemkv.ErrLicense) {
		e.abandon(j, err.Error())
		return err
	}
	files, warnings := collect(ctx, j.Dir, wanted)
	if ctx.Err() != nil {
		e.abandon(j, "interrupted")
		return ctx.Err()
	}
	if len(files) == 0 {
		msg := "nothing could be ripped"
		if len(problems) > 0 {
			msg += ": " + problems[len(problems)-1]
		} else if err != nil {
			msg += ": " + err.Error()
		}
		e.abandon(j, msg)
		return fmt.Errorf("%s: %s", j.Name(), msg)
	}
	if len(warnings) > 0 {
		warnings = append(warnings, problems...)
	}
	e.ripped(j.ID, files, warnings)
	return nil
}

// ripped hands a job over to the queue.
func (e *Engine) ripped(id string, files []job.File, warnings []string) {
	j := e.update(id, func(j *job.Job) {
		j.State, j.Files, j.Progress = job.Ripped, files, ""
		j.Warnings = append(j.Warnings, warnings...)
		j.Logf("ripped %d files", len(files))
	})
	log.Printf("%s: %s is ripped", j.ID, j.Name())
	if len(warnings) > 0 {
		e.notify("error", "%s: ripped with problems: %s", j.Name(), warnings[0])
	}
}

var titleNumber = regexp.MustCompile(`t(\d+)\.mkv$`)

// collect matches the files with the titles and checks that they are complete.
func collect(ctx context.Context, dir string, wanted []makemkv.Title) (files []job.File, warnings []string) {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.mkv"))
	found := map[int]bool{}
	for _, p := range paths {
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
		files = append(files, job.File{Name: name, Title: t.ID, Seconds: info.Seconds, Size: st.Size(), Chapters: t.Chapters,
			DiscBytes: t.Bytes, DiscSeconds: t.Seconds, Audio: info.Audio()})
	}
	for _, t := range wanted {
		if !found[t.ID] {
			warnings = append(warnings, fmt.Sprintf("title %d (%.0f minutes) is missing", t.ID, t.Seconds/60))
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
	done := 0.0
	for _, t := range tracks {
		name, warning, err := cdda.Rip(ctx, e.Config.CD.Command, dev, j.Dir, t, time.Duration(e.Config.CD.TrackMinutes)*time.Minute)
		if ctx.Err() != nil {
			e.abandon(j, "interrupted")
			return ctx.Err()
		}
		done += cdda.Seconds(toc, t)
		progress(done / total)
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
		e.abandon(j, "nothing could be ripped: "+warnings[0])
		return errors.New(warnings[0])
	}
	e.ripped(j.ID, files, warnings)
	return nil
}
