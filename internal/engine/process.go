package engine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/library"
	"github.com/sstark/doener/internal/media"
)

// stage is a kind of work. Those in different lanes run side by side, so that
// questions, CDs and finished movies don't have to wait for an encoding. A job
// is only ever in one stage, so nobody else works on it.
type stage struct {
	lane  int
	state job.State
	kind  job.Kind // "" = all
	run   func(*Engine, context.Context, *job.Job) error
}

const (
	lanes       = 3
	publishLane = 1
)

var stages = []stage{
	{0, job.Ripped, "", (*Engine).identify},
	{0, job.Ready, job.Music, (*Engine).prepare},
	{publishLane, job.Prepared, "", (*Engine).publish},
	{2, job.Ready, job.Video, (*Engine).prepare}, // one encoding at a time
}

// work works off the queue until quit is closed, and then what is left.
func (e *Engine) work(ctx context.Context, quit <-chan struct{}) {
	var workers sync.WaitGroup
	for lane := range lanes {
		workers.Go(func() {
			for ctx.Err() == nil {
				select {
				case <-quit:
					return
				default:
				}
				if !e.step(ctx, lane) {
					sleep(ctx, e.poll)
				}
			}
		})
	}
	workers.Wait()
	e.drain(ctx)
}

// drain works off the queue, one thing after the other.
func (e *Engine) drain(ctx context.Context) {
	for lane := 0; lane < lanes && ctx.Err() == nil; {
		if e.step(ctx, lane) {
			lane = 0 // which may have got new work
		} else {
			lane++
		}
	}
	e.scan(ctx) // if it was cancelled before
	// TODO: only a workaround, remove it once this is fixed:
	// https://github.com/audiobookshelf/audiobookshelf/issues/2127
	for len(e.shelved) > 0 && ctx.Err() == nil {
		e.chapters(ctx)
		sleep(ctx, e.poll)
	}
	e.chapters(ctx)
}

// step does one piece of work of a lane; false means nothing to do.
func (e *Engine) step(ctx context.Context, lane int) bool {
	jobs, err := e.Store.List()
	if err != nil {
		log.Print(err)
		return false
	}
	for _, stage := range stages {
		for _, j := range jobs {
			if stage.lane != lane || j.State != stage.state || stage.kind != "" && j.Kind != stage.kind || time.Now().Before(j.RetryAt) ||
				j.State == job.Prepared && !j.Publish && !e.Config.Library.AutoPublish {
				continue
			}
			ctx, rec := e.Records.Open(ctx, j.ID)
			defer rec.Close()
			if err := stage.run(e, ctx, j); err != nil && ctx.Err() == nil {
				e.later(j, err)
			}
			return true
		}
	}
	if lane == publishLane {
		e.scan(ctx)
		e.chapters(ctx) // TODO: remove with https://github.com/audiobookshelf/audiobookshelf/issues/2127
	}
	return false
}

// scan tells the media servers about what was published. It comes after the last
// of several jobs, because every request makes Jellyfin start over.
func (e *Engine) scan(ctx context.Context) {
	ctx = context.WithoutCancel(ctx) // also if doener is being stopped: nobody would do it later
	tell := func(due *bool, name string, scan func(context.Context) error) (ok bool) {
		if !*due {
			return true
		}
		*due = false
		if err := scan(ctx); err != nil {
			e.notify("error", "%s didn't scan the library: %v", name, err)
			return false
		}
		log.Printf("%s scans the library", name)
		return true
	}
	if e.Jellyfin != nil {
		tell(&e.videosDue, "Jellyfin", e.Jellyfin.Scan)
	}
	if e.Audiobookshelf != nil {
		// TODO: The result of tell is only for a workaround. Just call it, and let it
		// return nothing, once this is fixed:
		// https://github.com/audiobookshelf/audiobookshelf/issues/2127
		if !tell(&e.booksDue, "Audiobookshelf", e.Audiobookshelf.Scan) {
			e.shelved = nil // it was reported, and asking on would only take time
		}
	}
}

// errEncode marks errors that won't go away by waiting.
var errEncode = errors.New("encoding failed")

// later schedules another attempt. Network and NAS come back eventually, so
// there is no limit, except for encoding.
func (e *Engine) later(old *job.Job, err error) {
	wait := min(time.Minute<<min(old.Attempts, 10), time.Hour)
	j := e.update(old.ID, func(j *job.Job) {
		j.Attempts++
		j.Error, j.Progress = err.Error(), ""
		j.RetryAt = time.Now().Add(wait)
		if errors.Is(err, errEncode) && j.Attempts >= 3 {
			j.State = job.Failed
		}
		if j.Attempts == 1 || j.State == job.Failed {
			j.Logf("%v", err)
		}
	})
	if j.State == job.Failed {
		e.notify("error", "%s: %v. Giving up; try again with: doener retry %s", j.Name(), err, j.ID)
	} else {
		log.Printf("%s: %v (next attempt in %v)", j.ID, err, wait)
	}
}

func (e *Engine) identify(ctx context.Context, j *job.Job) error {
	log.Printf("%s: identifying %s", j.ID, j.Name())
	e.update(j.ID, func(j *job.Job) { j.Progress = "identifying" })
	done := e.recordIdentify(ctx, j)
	id, q, err := e.ID.Identify(ctx, j)
	done(id, q, err)
	if err != nil {
		return err
	}
	if q != nil {
		e.preview(ctx, j, q)
	}
	j = e.update(j.ID, func(j *job.Job) {
		j.Identity, j.Question = id, q
		if id != nil {
			if l := id.Languages; len(l) > 0 && l[0] != job.AllLanguages && j.Decision.Languages == nil {
				j.Logf("keeping only audio in %s", strings.Join(l, ", "))
			}
			for t, item := range id.Items {
				if item.Why != "" {
					j.Logf("title %d is left out: %s", t, item.Why)
				}
			}
		}
		j.Error, j.Progress, j.Attempts, j.RetryAt = "", "", 0, time.Time{}
		if q != nil {
			j.State = job.NeedsInput
			return
		}
		j.State = job.Ready
		j.Logf("identified as %s (%s)", j.Name(), id.Source)
	})
	e.wake(id)
	if q != nil {
		e.notify("question", "%s: %s (doener answer %s)", j.Name(), firstLine(q.Text), j.ID)
	} else {
		log.Printf("%s: this is %s (%s)", j.ID, j.Name(), id.Source)
	}
	return nil
}

// wake lets other discs of the same set try again, so that one answer is
// enough for all of them.
func (e *Engine) wake(id *job.Identity) {
	if id == nil || id.Album == nil || id.Album.ReleaseID == "" || id.Album.Discs < 2 {
		return
	}
	jobs, err := e.Store.List()
	if err != nil {
		log.Print(err)
	}
	waiting := func(j *job.Job) bool {
		return j.State == job.NeedsInput && j.Question != nil && j.Question.Kind == job.AskRelease && reflect.DeepEqual(j.Decision, job.Decision{Audiobook: j.Decision.Audiobook}) &&
			slices.ContainsFunc(j.Question.Choices, func(c job.Choice) bool { return c.Decision.ReleaseID == id.Album.ReleaseID })
	}
	for _, j := range jobs {
		if waiting(j) {
			e.update(j.ID, func(j *job.Job) {
				if waiting(j) { // not answered in the meantime
					j.State, j.Question = job.Ripped, nil
				}
			})
		}
	}
}

func firstLine(s string) string {
	for i, r := range s {
		if r == '\n' {
			return s[:i]
		}
	}
	return s
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// prepare encodes, tags and gets the artwork. Everything stays in the staging
// area; the library is not even looked at.
func (e *Engine) prepare(ctx context.Context, j *job.Job) error {
	// From here on the answers are final. They may have changed since the
	// list of jobs was read.
	ready, extras := false, false
	j, err := e.Store.Update(j.ID, func(j *job.Job) error {
		if ready = j.State == job.Ready; ready {
			j.Started, extras = true, j.Extras
		}
		return nil
	})
	if err != nil || !ready {
		return err
	}
	cover := ""
	if j.Kind == job.Music {
		cover = e.cover(ctx, j)
	}
	for i, f := range j.Files {
		if role := j.Identity.Items[f.Title].Role; role == job.RoleSkip || role == job.RoleDrop || role == "" || library.Unwanted(e.Config.Library, j, f) {
			continue
		}
		if err := e.convert(ctx, j, i, cover); err != nil {
			return err
		}
	}
	e.artwork(ctx, j)
	os.Remove(filepath.Join(j.Dir, workDir))
	os.RemoveAll(filepath.Join(j.Dir, previewDir))
	j = e.update(j.ID, func(j *job.Job) {
		j.State, j.Error, j.Progress, j.Attempts, j.RetryAt = job.Prepared, "", "", 0, time.Time{}
		if j.Extras != extras { // asked for in the meantime, so they were skipped
			j.State = job.Ready
			return
		}
		j.Logf("ready to be published")
	})
	if j.State != job.Prepared {
		return nil
	}
	if !e.Config.Library.AutoPublish {
		e.notify("done", "%s is finished in %s (doener publish %s)", nameWithEpisodes(j), j.Dir, j.ID)
	}
	return nil
}

// publish is the only step that touches the library. It moves the finished
// files there and never changes or replaces what exists. Every move is
// recorded, so it can be interrupted at any point.
func (e *Engine) publish(ctx context.Context, j *job.Job) error {
	started := slices.ContainsFunc(j.Files, func(f job.File) bool { return f.Dest != "" })
	if !j.Decision.Add && !started {
		path, err := e.conflict(j)
		if err != nil {
			return err
		}
		if path != "" {
			q := existsQuestion(j, path)
			e.update(j.ID, func(j *job.Job) { j.State, j.Question, j.Progress, j.Error = job.NeedsInput, q, "", "" })
			e.notify("question", "%s (doener answer %s)", firstLine(q.Text), j.ID)
			return nil
		}
	}
	// The main feature goes first, so that it gets the plain file name.
	var order []int
	for _, first := range []bool{true, false} {
		for i, f := range j.Files {
			if (j.Identity.Items[f.Title].Role == job.RoleMain) == first {
				order = append(order, i)
			}
		}
	}
	filed, mediaDir := 0, "" // where the main content goes, as opposed to extras
	for n, i := range order {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		f := j.Files[i]
		root, rel, err := library.Dest(e.Config.Library, j, f)
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}
		filed++
		if !f.Moved {
			if err := library.CheckRoot(root); err != nil {
				return err
			}
			e.update(j.ID, func(j *job.Job) { j.Progress = fmt.Sprintf("publishing %d/%d", n+1, len(order)) })
			if f, err = e.move(j, i, filepath.Join(root, rel)); err != nil {
				return err
			}
		}
		if j.Identity.Items[f.Title].Role != job.RoleExtra || mediaDir == "" && j.Identity.Type == "movie" {
			mediaDir = filepath.Dir(f.Dest)
			if j.Identity.Items[f.Title].Role == job.RoleExtra {
				mediaDir = filepath.Dir(mediaDir) // the movie's, not extras/
			}
		}
	}
	e.publishArtwork(j, mediaDir)
	var extras []int
	for _, f := range j.Files {
		unwanted := library.Unwanted(e.Config.Library, j, f)
		if unwanted {
			extras = append(extras, f.Title)
		}
		if unwanted || j.Identity.Items[f.Title].Role == job.RoleDrop {
			if err := os.Remove(abs(j, f.Name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Printf("%s: %v", j.ID, err)
			}
		}
	}
	os.Remove(j.Dir) // only succeeds if nothing is left
	j = e.update(j.ID, func(j *job.Job) {
		j.State, j.Error, j.Progress, j.Attempts, j.RetryAt = job.Done, "", "", 0, time.Time{}
		for _, t := range extras {
			if !slices.Contains(j.LeftOut, t) {
				j.LeftOut = append(j.LeftOut, t)
			}
		}
		j.Logf("published %d of %d files", filed, len(j.Files))
	})
	missing := ""
	if jobs, err := e.Store.List(); err == nil {
		for i, n := range identify.Missing(jobs, j.Identity) {
			missing += map[bool]string{true: "; still missing: disc ", false: ", "}[i == 0] + strconv.Itoa(n)
		}
	}
	e.notify("done", "%s is in the library%s", nameWithEpisodes(j), missing)
	if filed > 0 {
		if j.Kind == job.Video {
			e.videosDue = true
		} else if a := j.Identity.Album; a != nil && a.Audiobook && e.Config.Library.Audiobooks != "" {
			e.booksDue = true
			e.shelve(j) // TODO: remove with https://github.com/audiobookshelf/audiobookshelf/issues/2127
		}
	}
	return nil
}

// nameWithEpisodes shows that there may be more discs of the season.
func nameWithEpisodes(j *job.Job) string {
	if s := j.Identity.Episodes(); s != "" {
		return j.Name() + " (" + s + ")"
	}
	return j.Name()
}

// move brings one file to the library.
func (e *Engine) move(j *job.Job, i int, wanted string) (job.File, error) {
	f := j.Files[i]
	src := abs(j, f.Name)
	if f.Dest == "" {
		f.Dest = library.Free(wanted)
		e.setFile(j, i, f)
	} else if exists(f.Dest) && exists(src) {
		// Interrupted right before the source was deleted, unless somebody
		// else put another file there.
		a, err1 := os.Stat(src)
		b, err2 := os.Stat(f.Dest)
		if err1 == nil && err2 == nil && a.Size() == b.Size() {
			if err := os.Remove(src); err != nil {
				return f, err
			}
		} else {
			f.Dest = library.Free(wanted)
			e.setFile(j, i, f)
		}
	}
	if exists(src) || !exists(f.Dest) {
		if err := library.Move(src, f.Dest); err != nil {
			return f, err
		}
	}
	f.Moved = true
	e.setFile(j, i, f)
	return f, nil
}

func (e *Engine) setFile(j *job.Job, i int, f job.File) {
	j.Files[i] = f
	e.update(j.ID, func(j *job.Job) { j.Files[i] = f })
}

const workDir = "work"

// convert encodes a video or tags a track. The result replaces the rip.
func (e *Engine) convert(ctx context.Context, j *job.Job, i int, cover string) error {
	f := j.Files[i]
	if f.Encoded || f.Dest != "" {
		return nil
	}
	src := abs(j, f.Name)
	tmp := filepath.Join(j.Dir, workDir, f.Name)
	if err := os.MkdirAll(filepath.Dir(tmp), 0o755); err != nil {
		return err
	}
	if j.Kind == job.Music {
		name := fmt.Sprintf("track%02d.flac", f.Title)
		if j.IsMP3() {
			name = f.Name
		}
		tmp = filepath.Join(filepath.Dir(tmp), name)
		var err error
		if j.IsMP3() {
			err = media.MP3(src, tmp, mp3Tags(j, f.Title), cover)
		} else {
			err = media.FLAC(ctx, src, tmp, tags(j.Identity, f.Title), cover)
		}
		if err != nil {
			return fmt.Errorf("%w: %w", errEncode, err)
		}
		if err := os.Rename(tmp, abs(j, name)); err != nil {
			return err
		}
		f.Name, f.Encoded = name, true
		e.setFile(j, i, f)
		if src != abs(j, name) {
			return os.Remove(src)
		}
		return nil
	}
	if l := j.Identity.Languages; len(l) > 0 && l[0] != job.AllLanguages && !f.Trimmed {
		log.Printf("%s: title %d: keeping only audio in %s", j.ID, f.Title, strings.Join(l, ", "))
		err := media.KeepAudio(ctx, src, tmp, l)
		if err != nil && !errors.Is(err, media.ErrSkipped) {
			os.Remove(tmp)
			return fmt.Errorf("%w: %w", errEncode, err)
		}
		if err == nil {
			if err := os.Rename(tmp, src); err != nil {
				return err
			}
			if st, err := os.Stat(src); err == nil {
				f.Size = st.Size()
			}
		}
		f.Trimmed = true
		e.setFile(j, i, f)
	}
	if !e.Config.Encode.Enabled {
		return nil
	}
	if exists(src) {
		kind, err := discKind(ctx, j, src)
		if err != nil {
			return err
		}
		if slices.Contains(e.Config.Encode.Passthrough, kind) {
			return nil
		}
	}
	// The original is only moved away once the encoded file is complete.
	if exists(src) || !exists(tmp) {
		start := time.Now()
		log.Printf("%s: encoding title %d", j.ID, f.Title)
		e.update(j.ID, func(j *job.Job) { j.Progress = fmt.Sprintf("encoding title %d", f.Title) })
		c := e.Config.Encode
		err := media.Encode(ctx, src, tmp, media.EncodeOptions{Command: c.Command, Encoder: c.Encoder, Preset: c.Preset, Profile: c.Profile,
			SD: c.QualitySD, HD: c.QualityHD, UHD: c.QualityUHD, Deinterlace: c.Deinterlace, ExtraArgs: c.ExtraArgs, SkipHDR: c.SkipHDR,
			Audio: c.Audio, Surround: c.AudioBitrate, Stereo: c.StereoBitrate}, e.progress(j.ID, fmt.Sprintf("encoding title %d", f.Title)))
		if errors.Is(err, media.ErrSkipped) {
			log.Printf("%s: title %d: %v", j.ID, f.Title, err)
			return nil
		}
		if err != nil {
			os.Remove(tmp)
			return fmt.Errorf("%w: %w", errEncode, err)
		}
		if st, err := os.Stat(tmp); err == nil {
			log.Printf("%s: encoded title %d in %v, %.1f GB instead of %.1f GB", j.ID, f.Title, time.Since(start).Round(time.Second),
				float64(st.Size())/1e9, float64(f.Size)/1e9)
		}
		if dir := e.Config.Encode.OriginalDir; dir != "" {
			if err := library.CheckRoot(dir); err != nil {
				return err
			}
			if err := library.Move(src, library.Free(filepath.Join(dir, j.ID+" "+library.Clean(j.Name()), f.Name))); err != nil {
				return err
			}
		}
	}
	if err := os.Rename(tmp, src); err != nil {
		return err
	}
	if st, err := os.Stat(src); err == nil {
		f.Size = st.Size()
	}
	f.Encoded = true
	e.setFile(j, i, f)
	return nil
}

// discKind returns dvd, bluray or uhd, as in the passthrough setting.
func discKind(ctx context.Context, j *job.Job, path string) (string, error) {
	if strings.Contains(j.DiscType, "DVD") {
		return "dvd", nil
	}
	info, err := media.Probe(ctx, path)
	if err != nil {
		return "", err
	}
	if info.Width() > 1920 {
		return "uhd", nil
	}
	return "bluray", nil
}

// cover downloads the album cover. It is nice to have, so errors are ignored.
func (e *Engine) cover(ctx context.Context, j *job.Job) string {
	path := abs(j, "cover.jpg")
	if exists(path) {
		return path
	}
	var img []byte
	var err error
	if j.Identity.Album.ReleaseID != "" {
		img, err = e.ID.MB.Cover(ctx, j.Identity.Album.ReleaseID)
	}
	if a := j.Identity.Album; len(img) == 0 && e.Art != nil && a.ArtistID != "" {
		var url string
		if _, url, err = e.Art.Artist(ctx, a.ArtistID, a.GroupID); url != "" {
			img, err = e.Art.Download(ctx, url)
		}
	}
	if len(img) == 0 && err == nil && j.IsMP3() {
		img, err = media.Picture(ctx, abs(j, j.Files[0].Name))
	}
	if err != nil {
		log.Printf("%s: no cover: %v", j.ID, err)
	}
	if len(img) == 0 {
		return ""
	}
	if err := os.WriteFile(path, img, 0o644); err != nil {
		log.Print(err)
		return ""
	}
	return path
}

func tags(id *job.Identity, track int) []media.Tag {
	a, item := id.Album, id.Items[track]
	discs := strconv.Itoa(a.Discs)
	if a.AtLeast {
		discs = ""
	}
	t := []media.Tag{
		{Name: "TITLE", Value: item.Title}, {Name: "ARTIST", Value: item.Artist},
		{Name: "ALBUM", Value: id.Title}, {Name: "ALBUMARTIST", Value: a.Artist}, {Name: "DATE", Value: a.Date},
		{Name: "TRACKNUMBER", Value: strconv.Itoa(track)}, {Name: "TRACKTOTAL", Value: strconv.Itoa(a.Tracks)},
		{Name: "DISCNUMBER", Value: strconv.Itoa(a.Disc)}, {Name: "DISCTOTAL", Value: discs}, {Name: "DISCSUBTITLE", Value: a.DiscTitle},
		{Name: "MUSICBRAINZ_TRACKID", Value: item.MBID}, {Name: "MUSICBRAINZ_ALBUMID", Value: a.ReleaseID},
		{Name: "MUSICBRAINZ_RELEASEGROUPID", Value: a.GroupID}, {Name: "MUSICBRAINZ_ALBUMARTISTID", Value: a.ArtistID},
	}
	if a.Audiobook { // the reader is where Audiobookshelf looks for it
		t = append(t, media.Tag{Name: "GENRE", Value: "Audiobook"}, media.Tag{Name: "COMPOSER", Value: a.Reader})
	}
	if id.Year > 0 {
		t = append(t, media.Tag{Name: "ORIGINALYEAR", Value: strconv.Itoa(id.Year)})
	}
	return t
}

// Undo takes a filed job back out of the library, to identify it again.
func Undo(s *job.Store, c config.Library, id string) (*job.Job, error) {
	release, err := s.LockWorker()
	if errors.Is(err, job.ErrRunning) {
		return nil, fmt.Errorf("%w; stop it first", err)
	}
	if err != nil {
		return nil, err
	}
	defer release()
	return s.Update(id, func(j *job.Job) error {
		if j.State == job.Ripping || len(j.Files) == 0 {
			return fmt.Errorf("job %s has no files (it is %s)", j.ID, j.State)
		}
		if j.Identity != nil { // unwanted versions and extras are gone, if it was published
			j.Files = slices.DeleteFunc(j.Files, func(f job.File) bool {
				return (j.Identity.Items[f.Title].Role == job.RoleDrop || library.Unwanted(c, j, f)) && !exists(abs(j, f.Name))
			})
		}
		for i := range j.Files {
			f := &j.Files[i]
			if f.Dest == "" {
				continue
			}
			back := abs(j, f.Name)
			switch {
			case exists(back):
			case exists(f.Dest):
				if err := library.Move(f.Dest, back); err != nil {
					return err
				}
				removeEmpty(c, filepath.Dir(f.Dest))
			default:
				return fmt.Errorf("%s is gone; was it renamed?", f.Dest)
			}
			f.Dest, f.Moved = "", false
			if j.Kind == job.Music {
				f.Encoded = false // new tags
			}
		}
		removeArtwork(c, j.Artwork)
		j.Artwork = nil
		text := "What is it really?"
		if j.Identity != nil {
			text = fmt.Sprintf("It was filed as %s. What is it really?", j.Name())
		}
		kind := job.AskWork
		if j.Kind == job.Music {
			kind = job.AskRelease
		}
		j.Question = &job.Question{Kind: kind, Text: text, Asked: time.Now()}
		if j.Identity != nil && j.Identity.Album != nil && c.Audiobooks != "" {
			again, book, label := j.Decision, !j.Identity.Album.Audiobook, "The same, but music"
			if book {
				label = "The same, but an audiobook"
			}
			again.Audiobook, again.Add, again.Park = &book, false, false
			j.Question.Choices = []job.Choice{{Label: label, Decision: again}}
		}
		j.State, j.Identity, j.Decision, j.Error, j.Publish = job.NeedsInput, nil, job.Decision{}, "", false
		j.Started, j.AskAll = false, false
		j.Logf("taken back from the library")
		return nil
	})
}
