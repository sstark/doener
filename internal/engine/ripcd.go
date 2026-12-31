package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sstark/doener/internal/cdda"
	"github.com/sstark/doener/internal/drive"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/record"
	"github.com/sstark/doener/internal/spot"
)

func (e *Engine) ripCD(ctx context.Context, dev string) error {
	ctx, rec := e.Records.Start(ctx)
	defer rec.Close()
	toc, tracks, err := cdda.ReadTOC(dev)
	if err != nil {
		return err
	}
	rec.Add(record.Disc, map[string]any{"toc": toc, "tracks": tracks})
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
	rec.Bind(j.ID)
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
