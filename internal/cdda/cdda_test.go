package cdda

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sstark/doener/internal/drive"
	"github.com/sstark/doener/internal/job"
)

func TestDiscID(t *testing.T) {
	// Example from the MusicBrainz documentation.
	toc := &job.TOC{First: 1, Last: 6, Leadout: 95462, Offsets: []int{150, 15363, 32314, 46592, 63414, 80489}}
	if got := DiscID(toc); got != "49HHV7Eb8UKF3aQiNmu1GR8vKTY-" {
		t.Error(got)
	}
}

func TestEnhancedCD(t *testing.T) {
	toc, audio, err := BuildTOC([]drive.Track{{Number: 1, LBA: 0}, {Number: 2, LBA: 10000}, {Number: 3, LBA: 40000, Data: true}}, 60000)
	if err != nil || len(audio) != 2 || toc.Last != 2 || toc.Leadout != 40000+150-11400 {
		t.Error(toc, audio, err)
	}
}

func TestHidden(t *testing.T) {
	for _, c := range []struct {
		tracks []drive.Track
		want   float64
	}{
		{[]drive.Track{{Number: 1, LBA: 0}, {Number: 2, LBA: 10000}}, 0},
		{[]drive.Track{{Number: 1, LBA: 7500}, {Number: 2, LBA: 10000}}, 100},
		{[]drive.Track{{Number: 1, LBA: 7500, Data: true}, {Number: 2, LBA: 10000}}, 0},
	} {
		toc, audio, err := BuildTOC(c.tracks, 60000)
		if err != nil {
			t.Fatal(err)
		}
		if got := Hidden(toc, audio); got != c.want {
			t.Error(c.tracks, got)
		}
	}
}

func TestSilent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.wav")
	for _, c := range []struct {
		loud   int // offset of the only sound, 0 = none
		silent bool
	}{{0, true}, {44 + 50000, false}, {44 + 100*2352 - 1000, true}} { // the last is the start of track 1
		b := make([]byte, 44+100*2352)
		if c.loud > 0 {
			b[c.loud+1] = 0xc0 // negative
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := Peak(path); err != nil || (got <= Silence) != c.silent {
			t.Error(c, got, err)
		}
	}
}
