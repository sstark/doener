// Package cdda reads audio CDs.
package cdda

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sstark/doener/internal/drive"
	"github.com/sstark/doener/internal/job"
)

const (
	framesPerSecond = 75
	pregap          = 150
	// Gap between the audio and the data session of an enhanced CD.
	sessionGap = 11400
)

// ReadTOC reads the table of contents and the numbers of the audio tracks.
func ReadTOC(dev string) (*job.TOC, []int, error) {
	tracks, leadout, err := drive.ReadTOC(dev)
	if err != nil {
		return nil, nil, err
	}
	return buildTOC(tracks, leadout)
}

func buildTOC(tracks []drive.Track, leadout int) (*job.TOC, []int, error) {
	t := &job.TOC{Leadout: leadout + pregap}
	var audio []int
	for i, tr := range tracks {
		if tr.Data && i == len(tracks)-1 && i > 0 {
			t.Leadout = tr.LBA + pregap - sessionGap
			break
		}
		if t.First == 0 {
			t.First = tr.Number
		}
		t.Last = tr.Number
		t.Offsets = append(t.Offsets, tr.LBA+pregap)
		if !tr.Data { // old game CDs start with a data track
			audio = append(audio, tr.Number)
		}
	}
	if len(audio) == 0 {
		return nil, nil, errors.New("no audio tracks")
	}
	t.DiscID = DiscID(t)
	return t, audio, nil
}

// DiscID computes the MusicBrainz disc ID.
// https://musicbrainz.org/doc/Disc_ID_Calculation
func DiscID(t *job.TOC) string {
	h := sha1.New()
	fmt.Fprintf(h, "%02X%02X%08X", t.First, t.Last, t.Leadout)
	for n := 1; n <= 99; n++ {
		off := 0
		if i := n - t.First; i >= 0 && i < len(t.Offsets) {
			off = t.Offsets[i]
		}
		fmt.Fprintf(h, "%08X", off)
	}
	return strings.NewReplacer("+", ".", "/", "_", "=", "-").
		Replace(base64.StdEncoding.EncodeToString(h.Sum(nil)))
}

// Seconds returns the length of a track, by track number.
func Seconds(t *job.TOC, track int) float64 {
	i := track - t.First
	end := t.Leadout
	if i+1 < len(t.Offsets) {
		end = t.Offsets[i+1]
	}
	return float64(end-t.Offsets[i]) / framesPerSecond
}

// Rip reads one track into dir. If the careful mode fails or takes too long,
// the track is read again without error correction and a warning is returned.
func Rip(ctx context.Context, command, dev, dir string, track int, limit time.Duration) (name, warning string, err error) {
	name = fmt.Sprintf("track%02d.wav", track)
	path := filepath.Join(dir, name)
	run := func(extra ...string) error {
		tctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		args := append([]string{"-q", "-d", dev}, extra...)
		out, err := exec.CommandContext(tctx, command, append(args, fmt.Sprint(track), path)...).CombinedOutput()
		if tctx.Err() != nil {
			return tctx.Err()
		}
		if err != nil {
			return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
		}
		st, err := os.Stat(path)
		if err == nil && st.Size() <= 44 {
			err = errors.New("empty track")
		}
		return err
	}
	first := run()
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	if first == nil {
		return name, "", nil
	}
	if err := run("-Z"); err != nil {
		return "", "", fmt.Errorf("track %d: %w", track, err)
	}
	return name, fmt.Sprintf("track %d was read without error correction and may have glitches (%v)", track, first), nil
}
