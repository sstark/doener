package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sstark/doener/internal/cdda"
	"github.com/sstark/doener/internal/drive"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/record"
	"github.com/sstark/doener/internal/spot"
)

// RawCD is what the drive tells about an audio CD.
type RawCD struct {
	Entries []drive.Track `json:"entries"`
	Leadout int           `json:"leadout"`
	Text    []byte        `json:"text,omitempty"` // CD-Text
}

// CD is what that means.
type CD struct {
	TOC    *job.TOC    `json:"toc"`
	Tracks []int       `json:"tracks"`           // with audio
	Hidden float64     `json:"hidden,omitempty"` // seconds before track 1
	Text   *job.CDText `json:"cd_text,omitempty"`
}

// CDRecord is the line of record.Disc about an audio CD.
type CDRecord struct {
	Raw *RawCD `json:"raw_cd"`
	CD
	Error string `json:"error,omitempty"`
}

func readCD(dev string) (r RawCD, err error) {
	if r.Entries, r.Leadout, err = drive.ReadTOC(dev); err == nil {
		r.Text = drive.ReadCDText(dev)
	}
	return r, err
}

// Parse interprets what the drive has told.
func (r RawCD) Parse() (cd CD, err error) {
	if cd.TOC, cd.Tracks, err = cdda.BuildTOC(r.Entries, r.Leadout); err != nil {
		return cd, err
	}
	cd.Hidden = cdda.Hidden(cd.TOC, cd.Tracks)
	if titles, artists := drive.ParseCDText(r.Text); len(titles) > 0 {
		cd.Text = &job.CDText{Artist: artists[0], Title: titles[0], Titles: titles, Artists: artists}
	}
	return cd, nil
}

// ReadTrack is how reading a track ended. Track 0 is what lies before track 1.
type ReadTrack struct {
	Track   int    `json:"track"`
	Name    string `json:"name,omitempty"` // of the file, if there is one
	Warning string `json:"warning,omitempty"`
	Error   string `json:"error,omitempty"`
	Peak    int    `json:"peak,omitempty"` // how loud it is, only for track 0
}

// CDResult is what is made of that.
type CDResult struct {
	Files    []job.File `json:"files"`
	Warnings []string   `json:"warnings,omitempty"`
}

// CDEvent is a line of record.CD about the end of a track, or of all of them. The
// others are about each run of cdparanoia.
type CDEvent struct {
	Read   *ReadTrack `json:"read,omitempty"`
	Result *CDResult  `json:"result,omitempty"`
}

// Judge decides which tracks to keep and what to warn about. Without files, the
// warnings say why.
func (cd CD) Judge(tracks []ReadTrack) (r CDResult) {
	var bad []spot.Ring
	var hidden *job.File
	hiddenWarning := ""
	for _, t := range tracks {
		if t.Track == 0 {
			hidden, hiddenWarning = judgeHidden(t, cd.Hidden)
			continue
		}
		if !slices.Contains(cd.Tracks, t.Track) {
			continue // only in a replay, if the table of contents is read differently now
		}
		seconds := cdda.Seconds(cd.TOC, t.Track)
		if t.Error != "" || t.Warning != "" {
			from := cd.TOC.Offsets[t.Track-cd.TOC.First]
			bad = append(bad, spot.CD(cd.TOC.Leadout, from, from+int(seconds*75)))
			r.Warnings = append(r.Warnings, cmp.Or(t.Error, t.Warning))
		}
		if t.Error == "" {
			r.Files = append(r.Files, job.File{Name: t.Name, Title: t.Track, Seconds: seconds})
		}
	}
	if len(bad) > 0 {
		r.Warnings = append(r.Warnings, readErrors+spot.Describe(bad))
	}
	if len(r.Files) == 0 {
		return r
	}
	if hiddenWarning != "" {
		r.Warnings = append(r.Warnings, hiddenWarning)
	}
	if hidden != nil {
		r.Files = append([]job.File{*hidden}, r.Files...)
	}
	return r
}

// judgeHidden returns nil if there is only silence, or if the drive can't read it.
func judgeHidden(t ReadTrack, seconds float64) (*job.File, string) {
	switch {
	case t.Error != "":
		return nil, fmt.Sprintf("the %.0f seconds before track 1 can't be read, there may be a hidden track (%s)", seconds, t.Error)
	case t.Peak <= cdda.Silence:
		return nil, ""
	}
	return &job.File{Name: t.Name, Title: 0, Seconds: seconds}, t.Warning
}

// ripCD saves the tracks of an audio CD in the staging area, as a new job that is to
// be identified. If the table of contents can't be read, a failed job remains as a
// trace, like for other discs.
func (e *Engine) ripCD(ctx context.Context, dev string) error {
	raw, err := readCD(dev)
	return e.ripRawCD(ctx, dev, raw, err)
}

func (e *Engine) ripRawCD(ctx context.Context, dev string, raw RawCD, err error) error {
	ctx, rec := e.Records.Start(ctx)
	defer rec.Close()
	var cd CD
	if err == nil {
		cd, err = raw.Parse()
	}
	if err != nil {
		rec.Add(record.Disc, CDRecord{Raw: &raw, CD: cd, Error: err.Error()})
		j := &job.Job{Kind: job.Music, State: job.Failed, Drive: dev, DiscType: "Audio CD", Label: "unreadable disc", Error: err.Error()}
		if cerr := e.Store.Create(j, e.Config.StagingDir); cerr != nil {
			return cerr
		}
		rec.Bind(j.ID)
		os.Remove(j.Dir)
		return err
	}
	rec.Add(record.Disc, CDRecord{Raw: &raw, CD: cd})
	toc := cd.TOC
	fingerprint := "cd:" + toc.DiscID
	if e.duplicate(fingerprint) {
		return nil
	}
	total := cd.Hidden
	for _, t := range cd.Tracks {
		total += cdda.Seconds(toc, t)
	}
	if !e.waitForSpace(ctx, dev, int64(total*176400*2)) { // WAV and FLAC
		return cmp.Or(ctx.Err(), errRemoved)
	}
	j := &job.Job{Kind: job.Music, State: job.Ripping, Drive: dev, DiscType: "Audio CD", TOC: toc, Fingerprint: fingerprint,
		Label: fmt.Sprintf("audio CD, %d tracks", len(cd.Tracks)), CDText: cd.Text}
	if cd.Text != nil {
		j.DiscName = strings.Trim(cd.Text.Artist+" - "+cd.Text.Title, " -")
	}
	if err := e.Store.Create(j, e.Config.StagingDir); err != nil {
		return err
	}
	rec.Bind(j.ID)
	log.Printf("%s: ripping %s, %.0f minutes", j.ID, j.Name(), total/60)
	progress := e.progress(j.ID, "ripping")
	var read []ReadTrack
	done := 0.0
	for _, t := range cd.Tracks {
		read = append(read, e.readTrack(ctx, dev, j.Dir, t))
		if ctx.Err() != nil {
			e.abandon(j, "interrupted")
			return ctx.Err()
		}
		done += cdda.Seconds(toc, t)
		progress(done / total)
	}
	result := cd.Judge(read)
	if len(result.Files) == 0 {
		rec.Add(record.CD, CDEvent{Result: &result})
		first, where := result.Warnings[0], result.Warnings[len(result.Warnings)-1]
		e.abandon(j, "nothing could be ripped: "+first+"; "+strings.TrimPrefix(where, readErrors))
		return errors.New(first)
	}
	if cd.Hidden >= 1 {
		read = append(read, e.readTrack(ctx, dev, j.Dir, 0))
		if ctx.Err() != nil {
			e.abandon(j, "interrupted")
			return ctx.Err()
		}
		result = cd.Judge(read)
		if result.Files[0].Title == 0 {
			log.Printf("%s: found a hidden track before track 1, %.0f seconds", j.ID, cd.Hidden)
		} else {
			os.Remove(filepath.Join(j.Dir, "track00.wav"))
		}
	}
	rec.Add(record.CD, CDEvent{Result: &result})
	e.ripped(j.ID, result.Files, result.Warnings)
	return nil
}

func (e *Engine) readTrack(ctx context.Context, dev, dir string, track int) ReadTrack {
	r := ReadTrack{Track: track}
	var err error
	r.Name, r.Warning, err = cdda.Rip(ctx, e.Config.CD.Command, dev, dir, track, time.Duration(e.Config.CD.TrackMinutes)*time.Minute)
	if err == nil && track == 0 {
		r.Peak, err = cdda.Peak(filepath.Join(dir, r.Name))
	}
	if err != nil {
		r.Error = err.Error()
	}
	record.From(ctx).Add(record.CD, CDEvent{Read: &r})
	return r
}
