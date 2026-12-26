package cdda

import (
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
	toc, audio, err := buildTOC([]drive.Track{{Number: 1, LBA: 0}, {Number: 2, LBA: 10000}, {Number: 3, LBA: 40000, Data: true}}, 60000)
	if err != nil || len(audio) != 2 || toc.Last != 2 || toc.Leadout != 40000+150-11400 {
		t.Error(toc, audio, err)
	}
}
