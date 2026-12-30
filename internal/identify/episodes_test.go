package identify

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/tmdb"
)

// archive is a show in a made-up database, with the discs that were identified.
type archive struct {
	*testing.T
	x *Identifier
	n int
}

func newSeason(t *testing.T, runtimes ...int) *archive {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var eps []string
		for i, m := range runtimes {
			eps = append(eps, fmt.Sprintf(`{"episode_number":%d,"runtime":%d}`, i+1, m))
		}
		fmt.Fprintf(w, `{"episodes":[%s]}`, strings.Join(eps, ","))
	}))
	t.Cleanup(srv.Close)
	store, err := job.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := &config.Config{}
	c.Identify.TrustDiscOrder = true
	return &archive{T: t, x: &Identifier{Config: c, Store: store, TMDB: tmdb.New(srv.URL, "key", "en")}}
}

func title(n int, minutes float64, source string, languages ...string) job.File {
	f := job.File{Name: fmt.Sprintf("t%02d.mkv", n), Title: n, Seconds: minutes * 60, DiscSeconds: minutes * 60, Source: source}
	for _, l := range languages {
		f.Audio = append(f.Audio, job.Audio{Language: l})
	}
	return f
}

func bluray(n int, files ...job.File) *job.Job {
	return &job.Job{Kind: job.Video, State: job.Ripped, DiscType: "Blu-ray disc", Fingerprint: fmt.Sprint("disc", n),
		Label: fmt.Sprintf("SHOW_S1_D%d", n), Files: files}
}

func gone(j *job.Job, files ...job.File) *job.Job {
	for _, f := range files {
		f.Name = ""
		j.Gone = append(j.Gone, f)
		j.Warnings = append(j.Warnings, job.MissingWarning(f.Title, f.Seconds))
	}
	return j
}

// add identifies a disc, and keeps it for those that follow.
func (s *archive) add(j *job.Job) (map[int][]int, *job.Question) {
	s.Helper()
	l := job.ParseLabel(j.Label)
	id := &job.Identity{Type: "tv", TMDBID: 1, Title: "Show", Disc: l.Disc}
	id, q, err := s.x.show(context.Background(), j, l, tmdb.Work{TV: true, ID: 1, Title: "Show", Seasons: []int{1}}, id)
	if err != nil {
		s.Fatal(err)
	}
	if q != nil {
		return nil, q
	}
	j.Identity = id
	s.store(j)
	out := map[int][]int{}
	for t, item := range id.Items {
		if item.Role == job.RoleEpisode {
			out[t] = item.Episodes
		}
	}
	return out, nil
}

func (s *archive) store(j *job.Job) {
	s.Helper()
	if err := s.x.Store.Create(j, s.TempDir()); err != nil {
		s.Fatal(err)
	}
}

func (s *archive) is(j *job.Job, want map[int][]int) {
	s.Helper()
	got, q := s.add(j)
	if q != nil {
		s.Errorf("%s: %s", j.Label, q.Text)
	} else if !reflect.DeepEqual(got, want) {
		s.Errorf("%s: %v, not %v", j.Label, got, want)
	}
}

// asks expects a question with this doubt, and returns the proposal.
func (s *archive) asks(j *job.Job, doubt string) map[int][]int {
	s.Helper()
	got, q := s.add(j)
	if q == nil {
		s.Fatalf("%s: accepted %v", j.Label, got)
	}
	if !strings.Contains(q.Text, doubt) {
		s.Errorf("%s: %q isn't in %q", j.Label, doubt, q.Text)
	}
	return maps.Collect(func(yield func(int, []int) bool) {
		for t, nums := range q.Choices[0].Decision.Episodes {
			if len(nums) > 0 && !yield(t, nums) {
				return
			}
		}
	})
}

// The first season of Game of Thrones, whose discs doener once got wrong: on the
// first, MakeMKV's order isn't that of the episodes, and on the third there is a
// making-of that is as long as an episode.
var (
	throneTimes = []int{62, 56, 58, 56, 55, 53, 58, 59, 57, 53}
	throneDisc4 = []job.File{title(0, 57.8, "00806.mpls", "en", "de"), title(1, 58.1, "00807.mpls", "en", "de"), title(2, 56.3, "00808.mpls", "en", "de")}
)

func throneDiscs() []*job.Job {
	return []*job.Job{
		bluray(1, title(0, 55.3, "00801.mpls", "en", "de"), title(2, 61.6, "00800.mpls", "en", "de"), title(4, 30.7, "00285.mpls", "en")),
		bluray(2, title(0, 57.2, "00802.mpls", "en", "de"), title(1, 55.6, "00803.mpls", "en", "de"), title(2, 54.3, "00804.mpls", "en", "de")),
		bluray(3, title(0, 52.6, "00805.mpls", "en", "de"), title(4, 60.6, "00335.mpls", "en")),
	}
}

func (s *archive) thrones() {
	s.Helper()
	d := throneDiscs()
	s.is(d[0], map[int][]int{0: {2}, 2: {1}})
	s.is(d[1], map[int][]int{0: {3}, 1: {4}, 2: {5}})
	s.is(d[2], map[int][]int{0: {6}})
}

func TestThrones(t *testing.T) {
	s := newSeason(t, throneTimes...)
	s.thrones()
	s.is(bluray(4, throneDisc4...), map[int][]int{0: {7}, 1: {8}, 2: {9}})
	s.is(bluray(5, title(3, 53, "00809.mpls", "en", "de")), map[int][]int{3: {10}})
}

// Without the running times, the playlists have to do.
func TestThronesWithoutTimes(t *testing.T) {
	s := newSeason(t, make([]int, 10)...)
	s.thrones()
	s.is(bluray(4, throneDisc4...), map[int][]int{0: {7}, 1: {8}, 2: {9}})
}

func TestMissingKeepPlace(t *testing.T) {
	s := newSeason(t, throneTimes...)
	s.thrones()
	j := gone(bluray(4, throneDisc4[0], throneDisc4[2]), throneDisc4[1])
	s.is(j, map[int][]int{0: {7}, 2: {9}})
	if a := j.Identity.Absent; !reflect.DeepEqual(a, map[int][]int{1: {8}}) {
		t.Error(a)
	}
	// The last one of a disc is missing: the next disc must not take its number.
	s = newSeason(t, throneTimes...)
	s.thrones()
	s.is(gone(bluray(4, throneDisc4[:2]...), throneDisc4[2]), map[int][]int{0: {7}, 1: {8}})
	s.is(bluray(5, title(0, 53, "00809.mpls", "en", "de")), map[int][]int{0: {10}})

	// A job of an older version doesn't know the playlist.
	s = newSeason(t, throneTimes...)
	s.thrones()
	j = bluray(4, throneDisc4[:2]...)
	j.Warnings = []string{job.MissingWarning(2, 56.3*60)}
	if got := s.asks(j, "playlist of some titles is unknown"); !reflect.DeepEqual(got, map[int][]int{0: {7}, 1: {8}, 2: {9}}) {
		t.Error(got)
	}
	// The missing title alone, without knowing its place
	j = bluray(1, title(1, 56, "00801.mpls", "en", "de"))
	j.Partial = true
	newSeason(t, throneTimes...).asks(j, "their place among the episodes is unknown")
}

// Whatever is not clear must lead to a question.
func TestDoubts(t *testing.T) {
	both := []string{"en", "de"}
	for doubt, j := range map[string]*job.Job{
		"not numbered one after the other": bluray(1, title(0, 62, "00800.mpls", both...), title(1, 56, "00335.mpls", both...)),
		"may be an extra":                  bluray(1, title(0, 62, "00800.mpls", both...), title(1, 56, "00801.mpls", "en")),
		"the only one as long as":          bluray(1, title(0, 48, "00800.mpls", both...)),
		"other way round":                  bluray(1, title(0, 56, "1", both...), title(1, 62, "2", both...)),
		"but episode 2 is not":             bluray(1, title(0, 62, "1"), title(1, 48, "2"), title(2, 58, "3")),
	} {
		newSeason(t, throneTimes...).asks(j, doubt)
	}
	equal := []int{50, 50, 50, 50, 50, 50}

	// the disc before is not known
	newSeason(t, equal...).asks(bluray(2, title(0, 50, "00802.mpls"), title(1, 50, "00803.mpls")), "Which episodes")

	// The making-of counted as an episode, as it used to be: the discs after it must
	// not go along with that.
	s := newSeason(t, throneTimes...)
	d := throneDiscs()
	s.is(d[0], map[int][]int{0: {2}, 2: {1}})
	s.is(d[1], map[int][]int{0: {3}, 1: {4}, 2: {5}})
	d[2].Identity = &job.Identity{Type: "tv", TMDBID: 1, Title: "Show", Season: 1, Disc: 3, Items: map[int]job.Item{
		0: {Role: job.RoleEpisode, Episodes: []int{6}}, 4: {Role: job.RoleEpisode, Episodes: []int{7}}}}
	s.store(d[2])
	s.asks(bluray(4, throneDisc4...), "by the playlists this one starts with 7")

	// an episode twice
	s = newSeason(t, equal...)
	other := bluray(3, title(0, 50, "1"))
	other.Identity = &job.Identity{Type: "tv", TMDBID: 1, Title: "Show", Season: 1, Disc: 3, Items: map[int]job.Item{0: {Role: job.RoleEpisode, Episodes: []int{2}}}}
	s.store(other)
	s.asks(bluray(1, title(0, 50, "1"), title(1, 50, "2")), "that is already in job")

	// The answer of the user doesn't cover a title that came later.
	j := bluray(1, title(0, 50, "1"), title(1, 50, "2"))
	j.Decision.Episodes = map[int][]int{0: {1}}
	newSeason(t, equal...).asks(j, "title 1 is not in your earlier answer")

	// Discs of another edition hold other episodes.
	s = newSeason(t, equal...)
	dvd := bluray(1, title(0, 50, "1"), title(1, 50, "2"), title(2, 50, "3"))
	dvd.DiscType, dvd.Fingerprint = "DVD disc", "dvd"
	s.is(dvd, map[int][]int{0: {1}, 1: {2}, 2: {3}})
	s.is(bluray(1, title(0, 50, "00001.mpls"), title(1, 50, "00002.mpls")), map[int][]int{0: {1}, 1: {2}})
	s.is(bluray(2, title(0, 50, "00001.mpls"), title(1, 50, "00002.mpls")), map[int][]int{0: {3}, 1: {4}})
}

func TestAnswerWithMissing(t *testing.T) {
	j := gone(bluray(4, throneDisc4[:2]...), throneDisc4[2])
	j.Question = &job.Question{Kind: job.AskEpisodes, Choices: []job.Choice{{Decision: job.Decision{Episodes: map[int][]int{0: {8}, 1: {9}, 2: {10}}}}}}
	got, err := parseEpisodes(j, "7-9")
	if err != nil || !reflect.DeepEqual(got, map[int][]int{0: {7}, 1: {8}, 2: {9}}) {
		t.Error(got, err)
	}
	if a := absent(j, got); !slices.Equal(a[2], []int{9}) {
		t.Error(a)
	}
}
