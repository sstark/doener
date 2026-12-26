package musicbrainz

import (
	"context"
	"os"
	"testing"

	"github.com/sstark/doener/internal/job"
)

// TestLive asks the real service: DOENER_LIVE=1 go test ./internal/musicbrainz
func TestLive(t *testing.T) {
	if os.Getenv("DOENER_LIVE") == "" {
		t.Skip("DOENER_LIVE is not set")
	}
	c := New("https://musicbrainz.org/ws/2", "https://coverartarchive.org")
	ctx := context.Background()
	toc := &job.TOC{First: 1, Last: 6, Leadout: 95462, Offsets: []int{150, 15363, 32314, 46592, 63414, 80489}, DiscID: "49HHV7Eb8UKF3aQiNmu1GR8vKTY-"}
	found, exact, err := c.Lookup(ctx, toc)
	t.Log(len(found), exact, err)
	if err != nil || len(found) == 0 {
		t.Fatal("lookup")
	}
	r, err := c.Release(ctx, found[0].ID)
	if err != nil || len(r.Media) == 0 || len(r.Media[0].Tracks) == 0 {
		t.Fatal("release", r, err)
	}
	t.Log(r.Artist, r.Title, r.Media[0].Tracks[0].Title)
	hits, err := c.Search(ctx, r.Artist.String()+" "+r.Title, r.Media[0].TrackCount)
	t.Log(len(hits), err)
	rec, err2 := c.WithRecording(ctx, r.Media[0].Tracks[0].Recording.ID, r.Media[0].TrackCount)
	t.Log(len(rec), err2)
	if err != nil || err2 != nil || len(hits) == 0 || len(rec) == 0 {
		t.Error("search")
	}
	img, err := c.Cover(ctx, r.ID)
	t.Log(len(img), err)
}
