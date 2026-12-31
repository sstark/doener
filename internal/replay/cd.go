package replay

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/sstark/doener/internal/engine"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/record"
)

// cd is what an audio CD was understood as, and is now.
type cd struct{ then, now engine.CD }

// cd interprets again what the drive has said about an audio CD, and how reading its
// tracks ended.
func (x *runner) cd(dir string) {
	var disc *engine.CDRecord
	for _, l := range record.Decode[engine.CDRecord](x.files[path.Join(dir, record.Disc)]) {
		if l.Raw != nil {
			disc = &l
			break
		}
	}
	if disc == nil {
		return
	}
	now, err := disc.Raw.Parse()
	x.printf("\nAudio CD%s\n", where(dir))
	failure := ""
	if err != nil {
		failure = err.Error()
		if len(disc.Raw.Entries) == 0 { // the drive has already failed
			failure = disc.Error
		}
	}
	details := ""
	if !same(disc.CD, now) {
		details = "what is not shown here"
	}
	x.compare(describeCD(disc.CD, disc.Error), describeCD(now, failure), details)
	if disc.Error != "" || err != nil {
		return
	}
	x.cds[dir] = &cd{disc.CD, now}

	var read []engine.ReadTrack
	var then *engine.CDResult
	for _, e := range record.Decode[engine.CDEvent](x.files[path.Join(dir, record.CD)]) {
		if e.Read != nil {
			read = append(read, *e.Read)
		}
		if e.Result != nil {
			then = e.Result
		}
	}
	if then == nil {
		return // interrupted
	}
	x.printf("\nTracks%s\n", where(dir))
	result := now.Judge(read)
	details = ""
	if !same(then, result) {
		details = "the lengths or names of the files"
	}
	x.compare(describeTracks(*then), describeTracks(result), details)
}

// same compares what is left of two values in JSON.
func same(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(x) == string(y)
}

func describeCD(c engine.CD, failure string) string {
	if failure != "" || c.TOC == nil {
		return "error: " + cmp.Or(failure, "no table of contents")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d tracks, disc ID %s\n", len(c.Tracks), c.TOC.DiscID)
	if c.Hidden >= 1 {
		fmt.Fprintf(&b, "%.0f seconds before track 1\n", c.Hidden)
	}
	if t := c.Text; t != nil {
		fmt.Fprintf(&b, "CD-Text: %s - %s\n", t.Artist, t.Title)
		for _, n := range slices.Sorted(maps.Keys(t.Titles)) {
			if n > 0 {
				fmt.Fprintf(&b, "  %d. %s\n", n, t.Titles[n])
			}
		}
	}
	return b.String()
}

func describeTracks(r engine.CDResult) string {
	text := fmt.Sprintf("%d tracks", len(r.Files))
	if slices.ContainsFunc(r.Files, func(f job.File) bool { return f.Title == 0 }) {
		text += ", one of them hidden"
	}
	return text + "\n" + strings.Join(r.Warnings, "\n")
}
