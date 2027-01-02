package engine

import (
	"cmp"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sstark/doener/internal/drive"
	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/iso9660"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/media"
	"github.com/sstark/doener/internal/record"
	"github.com/sstark/doener/internal/spot"
)

const mp3Disc = "MP3 disc"

// MP3Record is the line of record.Disc about an album on a disc with MP3 files.
type MP3Record struct {
	TOC   *job.TOC    `json:"toc,omitempty"`
	Text  *job.CDText `json:"cd_text,omitempty"`
	Files []job.File  `json:"files,omitempty"`
	Error string      `json:"error,omitempty"`
}

// data is a disc with MP3 files.
type data struct {
	label  string
	files  []iso9660.File // the MP3s, in order
	others int            // files with audio in other formats
}

// ripData archives a disc that is no audio CD: a video, or MP3 files.
func (e *Engine) ripData(ctx context.Context, dev string) error {
	if d := findMP3(ctx, dev); len(d.files) > 0 {
		return e.ripMP3(ctx, dev, d)
	}
	return e.ripVideo(ctx, dev)
}

// findMP3 looks for MP3 files. It finds none if there is a video as well, or if the
// disc can't be read.
func findMP3(ctx context.Context, dev string) data {
	found := make(chan data, 1)
	go func() {
		var d data
		f, err := os.Open(dev)
		if err != nil {
			found <- data{} // MakeMKV will tell
			return
		}
		defer f.Close()
		video := false
		d.label, err = iso9660.Walk(f, drive.LastSession(dev), func(f iso9660.File) bool {
			name := strings.ToUpper(path.Base(f.Path))
			switch ext := path.Ext(name); {
			case f.Dir:
				video = video || name == "VIDEO_TS" || name == "BDMV"
			case strings.HasPrefix(name, "._"): // what a Mac leaves behind
			case ext == ".MP3" && f.Size > 0:
				d.files = append(d.files, f)
			case slices.Contains([]string{".M4A", ".M4B", ".AAC", ".OGG", ".OPUS", ".WMA", ".FLAC", ".WAV"}, ext):
				d.others++
			}
			return !video
		})
		if err != nil && len(d.files) > 0 {
			log.Printf("%s: some files may be missing: %v", dev, err)
		}
		if video {
			d = data{}
		}
		slices.SortStableFunc(d.files, func(a, b iso9660.File) int { return natural(a.Path, b.Path) })
		found <- d
	}()
	select {
	case d := <-found:
		return d
	case <-ctx.Done():
	case <-time.After(time.Minute): // a bad disc can block for long
	}
	return data{}
}

var number = regexp.MustCompile(`\d+`)

// natural compares names so that 2 comes before 10.
func natural(a, b string) int {
	pad := func(s string) string {
		return number.ReplaceAllStringFunc(strings.ToLower(s), func(n string) string { return fmt.Sprintf("%020s", n) })
	}
	return cmp.Or(cmp.Compare(pad(a), pad(b)), cmp.Compare(a, b))
}

// ripMP3 copies the MP3 files to the staging area. Each album becomes a job of its own,
// and is then treated like an audio CD.
func (e *Engine) ripMP3(ctx context.Context, dev string, d data) error {
	ctx, rec := e.Records.Start(ctx)
	defer rec.Close()
	sum, size := sha1.New(), int64(0)
	for _, f := range d.files {
		fmt.Fprintf(sum, "%s %d\n", f.Path, f.Size)
		size += f.Size
	}
	fingerprint := fmt.Sprintf("mp3:%x", sum.Sum(nil))
	if e.duplicate(fingerprint) {
		return nil
	}
	if !e.waitForSpace(ctx, dev, 2*size) { // they are copied again to tag them
		return cmp.Or(ctx.Err(), errRemoved)
	}
	j := &job.Job{Kind: job.Music, State: job.Ripping, Drive: dev, DiscType: mp3Disc, Fingerprint: fingerprint,
		Label: cmp.Or(d.label, fmt.Sprintf("%s, %d files", mp3Disc, len(d.files)))}
	if err := e.Store.Create(j, e.Config.StagingDir); err != nil {
		return err
	}
	rec.Bind(j.ID)
	log.Printf("%s: copying %d MP3 files from %s, %.1f GB", j.ID, len(d.files), j.Name(), float64(size)/1e9)
	tracks, warnings, err := e.copyMP3(ctx, dev, j, d.files, size)
	if ctx.Err() != nil {
		e.abandon(j, "interrupted")
		return ctx.Err()
	}
	if err == nil && len(tracks) == 0 {
		err = errors.New("nothing could be copied: " + strings.Join(warnings[max(0, len(warnings)-2):], "; "))
	}
	if err != nil {
		rec.Add(record.Disc, MP3Record{Error: err.Error()})
		e.abandon(j, err.Error())
		return err
	}
	if d.others > 0 {
		warnings = append(warnings, fmt.Sprintf("%d files with audio in other formats than MP3 were left out", d.others))
	}

	albums := split(tracks, d.label)
	// The first one stays in this job and comes last. Until then, the others don't say
	// which disc they are from: if something goes wrong, the disc can be read again.
	var others []string
	for i, a := range slices.Backward(albums) {
		o, orec, warn := j, rec, []string(nil)
		if i > 0 {
			o = &job.Job{Kind: job.Music, State: job.Ripping, Drive: dev, DiscType: mp3Disc, Label: j.Label}
			if err := e.Store.Create(o, e.Config.StagingDir); err != nil {
				e.abandon(j, err.Error())
				return err
			}
			others = append(others, o.ID)
			_, orec = e.Records.Start(ctx)
			orec.Bind(o.ID)
		} else {
			warn = warnings
		}
		files := make([]job.File, len(a.tracks))
		for n, t := range a.tracks {
			files[n] = job.File{Name: fmt.Sprintf("track%02d.mp3", a.numbers[n]), Title: a.numbers[n], Seconds: t.seconds, Source: t.path}
			if err := os.Rename(abs(j, t.name), abs(o, files[n].Name)); err != nil {
				if i > 0 {
					orec.Close()
					e.abandon(o, err.Error())
				}
				e.abandon(j, err.Error())
				return err
			}
		}
		toc, text := a.toc(), a.text()
		if len(albums) == 1 { // otherwise, the label is about all of them
			text.Disc = identify.LabelDisc(d.label, a.name)
		}
		orec.Add(record.Disc, MP3Record{TOC: toc, Text: text, Files: files})
		e.update(o.ID, func(j *job.Job) { j.TOC, j.CDText, j.DiscName = toc, text, a.name })
		e.ripped(o.ID, files, warn)
		if i > 0 {
			orec.Close()
		}
	}
	for _, id := range others {
		e.update(id, func(j *job.Job) { j.Fingerprint = fingerprint })
	}
	return nil
}

// copyMP3 copies the files and reads their tags. Files that can't be used are left out
// with a warning.
func (e *Engine) copyMP3(ctx context.Context, dev string, j *job.Job, files []iso9660.File, size int64) (tracks []mp3, warnings []string, err error) {
	src, err := os.Open(dev)
	if err != nil {
		return nil, nil, err
	}
	defer src.Close()
	progress := e.progress(j.ID, "copying")
	var bad []int64
	done := int64(0)
	for i, f := range files {
		name := fmt.Sprintf("file%05d.mp3", i)
		lost, err := copyFile(ctx, src, f, abs(j, name), func(n int64) { progress(float64(done+n) / float64(size)) })
		done += f.Size
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		bad = append(bad, lost...)
		switch {
		case errors.Is(err, errUnreadable):
			os.Remove(abs(j, name))
			warnings = append(warnings, fmt.Sprintf("%s is missing: it can't be read", f.Path))
			continue
		case err != nil: // e.g. no space left
			return nil, nil, err
		case len(lost) > 0:
			warnings = append(warnings, fmt.Sprintf("%s has %d gaps because of read errors", f.Path, len(lost)))
		}
		info, err := media.Probe(ctx, abs(j, name))
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if err != nil || info.Seconds <= 0 {
			os.Remove(abs(j, name))
			warnings = append(warnings, fmt.Sprintf("%s was left out: it is damaged or no MP3 file", f.Path))
			continue
		}
		tracks = append(tracks, mp3{path: f.Path, name: name, seconds: info.Seconds, tags: info.Tags})
	}
	if disc := drive.Size(dev); len(bad) > 0 && disc > 0 {
		var rings []spot.Ring
		for _, pos := range bad {
			if disc < 1e9 { // a CD
				rings = append(rings, spot.CD(int(disc/iso9660.Block), int(pos/iso9660.Block), int(pos/iso9660.Block)))
			} else {
				rings = append(rings, spot.Disc{DiscSize: disc}.Video(pos))
			}
		}
		warnings = append(warnings, readErrors+spot.Describe(rings))
	}
	return tracks, warnings, nil
}

var errUnreadable = errors.New("can't be read")

// copyFile copies a file from the disc. A few blocks that can't be read are replaced by
// zeros, which players skip. It returns where they are on the disc.
func copyFile(ctx context.Context, src io.ReaderAt, f iso9660.File, dst string, progress func(int64)) (bad []int64, err error) {
	const most = 50 // each of them may take the drive many seconds
	out, err := os.Create(dst)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	buf := make([]byte, 32*iso9660.Block)
	for pos := int64(0); pos < f.Size; pos += int64(len(buf)) {
		if ctx.Err() != nil {
			return bad, ctx.Err()
		}
		b := buf[:min(int64(len(buf)), f.Size-pos)]
		if n, _ := src.ReadAt(b, f.Start+pos); n < len(b) {
			for i := 0; i < len(b) && ctx.Err() == nil; i += iso9660.Block {
				part := b[i:min(i+iso9660.Block, len(b))]
				at := f.Start + pos + int64(i)
				if n, _ := src.ReadAt(part, at); n == len(part) {
					continue
				}
				clear(part)
				if bad = append(bad, at); len(bad) > most {
					return bad, errUnreadable
				}
			}
		}
		if _, err := out.Write(b); err != nil {
			return bad, err
		}
		progress(pos + int64(len(b)))
	}
	if int64(len(bad))*iso9660.Block >= f.Size {
		return bad, errUnreadable
	}
	return bad, out.Close()
}

// mp3 is a file that was copied.
type mp3 struct {
	path    string // on the disc
	name    string // in the staging area
	seconds float64
	tags    map[string]string
}

func (t mp3) artist() string { return cmp.Or(t.tags["album_artist"], t.tags["artist"]) }

// track returns the number of the track in the tags, or 0.
func (t mp3) track() int {
	s, _, _ := strings.Cut(t.tags["track"], "/")
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

var leadingNumber = regexp.MustCompile(`^\d{1,3}(?:\s*[-._)]\s*|\s+)`)

// title is the one in the tags, or the name of the file without its number.
func (t mp3) title() string {
	if s := strings.TrimSpace(t.tags["title"]); s != "" {
		return s
	}
	s := strings.TrimSuffix(path.Base(t.path), path.Ext(t.path))
	if !strings.Contains(s, " ") {
		s = strings.ReplaceAll(s, "_", " ")
	}
	return strings.TrimSpace(cmp.Or(leadingNumber.ReplaceAllString(s, ""), s))
}

// album is a part of the disc that is filed on its own.
type album struct {
	name    string // for messages, or to guess what it is
	title   string // "" = the tags don't say
	tracks  []mp3
	numbers []int
}

const variousNames = "Various Artists"

// split finds out which files belong together. That is decided for each directory:
//
//   - If its files have the name of an album, it is that one, together with other
//     directories that have the same: CD 1, CD 2. There may also be several albums.
//     A few files may lack the name.
//   - If there are about as many albums as files, it is a compilation of its own.
//   - Everything without a name belongs together: these are mostly the chapters of an
//     audiobook.
func split(tracks []mp3, label string) (albums []album) {
	var dirs []string
	in := map[string][]mp3{}
	for _, t := range tracks {
		d := path.Dir(t.path)
		if in[d] == nil {
			dirs = append(dirs, d)
		}
		in[d] = append(in[d], t)
	}
	index := map[string]int{}
	add := func(key, title string, t mp3) {
		i, ok := index[key]
		if !ok {
			i = len(albums)
			index[key] = i
			albums = append(albums, album{title: title})
		}
		albums[i].tracks = append(albums[i].tracks, t)
	}
	for _, d := range dirs {
		names, tagged := map[string][]mp3{}, 0
		for _, t := range in[d] {
			if a := strings.TrimSpace(t.tags["album"]); a != "" {
				tagged++
				key := identify.AlbumName("", a)
				names[key] = append(names[key], t)
			}
		}
		for _, t := range in[d] {
			a := strings.TrimSpace(t.tags["album"])
			if len(names) == 1 && a == "" && tagged*2 > len(in[d]) {
				for _, others := range names {
					a = strings.TrimSpace(others[0].tags["album"])
				}
			}
			switch {
			case tagged == 0:
				add("", "", t)
			case tagged*2 <= len(in[d]) || len(names) > 1 && (tagged < len(in[d]) || len(in[d]) < 3*len(names)):
				add("dir "+d, "", t)
			default:
				key := identify.AlbumName("", a)
				add("album "+identify.AlbumName(albumArtist(names[key]), a), a, t)
			}
		}
	}
	for i := range albums {
		albums[i].finish(label)
	}
	return albums
}

// albumArtist is the one that all files have.
func albumArtist(tracks []mp3) string {
	for _, field := range []func(mp3) string{mp3.artist, func(t mp3) string { return t.tags["artist"] }} {
		if a := common(tracks, field); a != "" {
			return a
		}
	}
	if !slices.ContainsFunc(tracks, func(t mp3) bool { return t.artist() != "" }) {
		return ""
	}
	return variousNames
}

// common returns the value that all files have, or "".
func common(tracks []mp3, field func(mp3) string) string {
	first := strings.TrimSpace(field(tracks[0]))
	if slices.ContainsFunc(tracks, func(t mp3) bool { return strings.TrimSpace(field(t)) != first }) {
		return ""
	}
	return first
}

// finish puts the files in order, numbers them, and names the album.
func (a *album) finish(label string) {
	dirs := map[string]bool{}
	numbers := map[int]bool{}
	for _, t := range a.tracks {
		dirs[path.Dir(t.path)] = true
		if n := t.track(); n > 0 && n <= 999 {
			numbers[n] = true
		}
	}
	// Numbers in the tags are only of use if they are complete and within one
	// directory. Otherwise, count on.
	if tagged := len(dirs) == 1 && len(numbers) == len(a.tracks); tagged {
		slices.SortStableFunc(a.tracks, func(x, y mp3) int { return cmp.Compare(x.track(), y.track()) })
		for _, t := range a.tracks {
			a.numbers = append(a.numbers, t.track())
		}
	} else {
		for i := range a.tracks {
			a.numbers = append(a.numbers, i+1)
		}
	}
	if a.title != "" {
		// The directories of a set may differ in the number of the disc.
		if t := common(a.tracks, func(t mp3) string { return cmp.Or(t.tags["album"], a.title) }); t == "" {
			a.title = identify.WithoutDisc(a.title)
		}
		a.name = strings.Trim(albumArtist(a.tracks)+" - "+a.title, " -")
		return
	}
	dir := path.Dir(a.tracks[0].path)
	for d := range dirs { // what they have in common
		for dir != "/" && d != dir && !strings.HasPrefix(d, dir+"/") {
			dir = path.Dir(dir)
		}
	}
	a.name = strings.ReplaceAll(path.Base(dir), "_", " ")
	if dir == "/" {
		a.name = cmp.Or(strings.ReplaceAll(label, "_", " "), mp3Disc)
	}
}

// toc makes a table of contents from the lengths, as if it were an audio CD. Missing
// tracks have no length, so that it doesn't match anything by mistake.
func (a *album) toc() *job.TOC {
	toc := &job.TOC{First: 1, Last: slices.Max(a.numbers)}
	at := 150.0
	for n := 1; n <= toc.Last; n++ {
		toc.Offsets = append(toc.Offsets, int(at))
		if i := slices.Index(a.numbers, n); i >= 0 {
			at += a.tracks[i].seconds * 75
		}
	}
	toc.Leadout = int(at)
	return toc
}

var year = regexp.MustCompile(`^\d{4}`)

// text is what the tags say, in the form of CD-Text.
func (a *album) text() *job.CDText {
	tag := func(name string) func(mp3) string { return func(t mp3) string { return t.tags[name] } }
	c := &job.CDText{Title: a.title, Artist: albumArtist(a.tracks), Genre: common(a.tracks, tag("genre")),
		Titles: map[int]string{}, Artists: map[int]string{}, Composers: map[int]string{}}
	c.Year, _ = strconv.Atoi(common(a.tracks, func(t mp3) string { return year.FindString(t.tags["date"]) }))
	for i, t := range a.tracks {
		n := a.numbers[i]
		c.Titles[n] = t.title()
		if s := t.tags["artist"]; s != "" && s != c.Artist {
			c.Artists[n] = s
		}
		if s := t.tags["composer"]; s != "" {
			c.Composers[n] = s
		}
	}
	return c
}

// mp3Tags adds what the files had themselves and nobody else knows.
func mp3Tags(j *job.Job, track int) []media.Tag {
	t := tags(j.Identity, track)
	if j.CDText != nil && !j.Identity.Album.Audiobook {
		t = append(t, media.Tag{Name: "GENRE", Value: j.CDText.Genre}, media.Tag{Name: "COMPOSER", Value: j.CDText.Composers[track]})
	}
	return t
}
