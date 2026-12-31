package gnudb

import (
	"testing"

	"github.com/sstark/doener/internal/job"
)

func TestDiscID(t *testing.T) {
	toc := &job.TOC{First: 1, Last: 6, Leadout: 95462, Offsets: []int{150, 15363, 32314, 46592, 63414, 80489}}
	// digit sums 2+6+16+... of the start seconds, 1270 seconds, 6 tracks
	if got := discID(toc); got[2:] != "04f606" {
		t.Error(got)
	}
}

func TestParse(t *testing.T) {
	r := parse([]string{"# xmcd", "DTITLE=5uu's / Hunger's", "DTITLE= Teeth", "DYEAR=1994", "DGENRE=Rock", "TTITLE0=Well", "TTITLE1=Mangate"}, 1)
	if r.Artist != "5uu's" || r.Title != "Hunger's Teeth" || r.Year != 1994 || r.Genre != "Rock" || r.Titles[2] != "Mangate" {
		t.Errorf("%+v", r)
	}
}
