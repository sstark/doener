package identify

import (
	"reflect"
	"testing"

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/tmdb"
)

func TestParseLabel(t *testing.T) {
	for in, want := range map[string]Label{
		"THE_KNICK_S1_D2":         {"THE KNICK", 1, 2},
		"FRIENDS_S01D03":          {"FRIENDS", 1, 3},
		"TATORT_STAFFEL_2_DISC_1": {"TATORT", 2, 1},
		"BLADE_RUNNER_PAL":        {"BLADE RUNNER", 0, 0},
		"Sherlock: Season 3":      {"Sherlock", 3, 0},
		"DVD_VIDEO":               {},
		"BDROM":                   {},
		"12_MONKEYS":              {"12 MONKEYS", 0, 0},
		"DISTRICT_9":              {"DISTRICT 9", 0, 0},
		"SE7EN":                   {"SE7EN", 0, 0},
	} {
		if got := ParseLabel(in); got != want {
			t.Errorf("%s: %+v", in, got)
		}
	}
}

func TestSimilarity(t *testing.T) {
	for _, p := range [][2]string{{"DIE FABELHAFTE WELT DER AMELIE", "Die fabelhafte Welt der Amélie"},
		{"FUER ELISE", "Für Elise"}, {"FUR ELISE", "Für Elise"}, {"BLADERUNNER", "Blade Runner"}, {"MATRIX", "The Matrix"}} {
		if s := Similarity(p[0], p[1]); s != 1 {
			t.Error(p, s)
		}
	}
	if s := Similarity("ALIEN", "Amélie"); s > 0.5 {
		t.Error(s)
	}
}

func seasonOf(n, minutes int) (eps []tmdb.Episode) {
	for i := range n {
		eps = append(eps, tmdb.Episode{Number: i + 1, Runtime: minutes})
	}
	return
}

func files(minutes ...float64) (f []job.File) {
	for i, m := range minutes {
		f = append(f, job.File{Title: i, Seconds: m * 60})
	}
	return
}

func TestPlanEpisodes(t *testing.T) {
	// play all, three episodes, an extra
	p := planEpisodes(files(150, 50, 49, 51, 8), seasonOf(10, 50), 4)
	want := map[int][]int{0: {job.LeaveOut}, 1: {4}, 2: {5}, 3: {6}, 4: {}}
	if !reflect.DeepEqual(p.mapping, want) || len(p.doubts) > 0 {
		t.Error(p)
	}
	// double episode
	p = planEpisodes(files(88, 44, 43, 44), seasonOf(10, 44), 1)
	if want := map[int][]int{0: {1, 2}, 1: {3}, 2: {4}, 3: {5}}; !reflect.DeepEqual(p.mapping, want) || len(p.doubts) == 0 {
		t.Error(p)
	}
	// double episode or "play all"?
	if p = planEpisodes(files(88, 44, 43), seasonOf(10, 44), 1); len(p.doubts) == 0 {
		t.Error(p)
	}
	// more titles than episodes
	if p = planEpisodes(files(50, 50, 50), seasonOf(2, 50), 1); len(p.doubts) == 0 {
		t.Error(p)
	}
}

func TestAssignMovie(t *testing.T) {
	got := assignMovie(files(20, 117, 137), 117)
	if got[0].Role != job.RoleExtra || got[1].Role != job.RoleMain || got[2].Role != job.RoleVersion {
		t.Error(got)
	}
	if got := assignMovie(files(20, 45), 117); got[1].Role != job.RoleExtra {
		t.Error("bonus disc", got)
	}
}

func TestParse(t *testing.T) {
	j := &job.Job{Kind: job.Video, Files: files(150, 50, 50, 8), Question: &job.Question{Kind: job.AskEpisodes,
		Choices: []job.Choice{{Decision: job.Decision{Episodes: map[int][]int{0: {job.LeaveOut}, 1: {1}, 2: {2}, 3: {}}}}}}}
	eps := func(in string) map[int][]int {
		d, err := Parse(j, in)
		if err != nil {
			t.Error(in, err)
		}
		return d.Episodes
	}
	if got := eps("5-6"); !reflect.DeepEqual(got, map[int][]int{0: {job.LeaveOut}, 1: {5}, 2: {6}, 3: {}}) {
		t.Error(got)
	}
	if got := eps("1=7+8, 2=extra"); !reflect.DeepEqual(got, map[int][]int{0: {job.LeaveOut}, 1: {7, 8}, 2: {}, 3: {}}) {
		t.Error(got)
	}
	for _, bad := range []string{"5-9", "1=2", "9=1", "nonsense", "7", ""} {
		if d, err := Parse(j, bad); err == nil {
			t.Error(bad, d)
		}
	}
	j.Question = &job.Question{Kind: job.AskWork}
	for in, want := range map[string]job.Decision{
		"movie Dune (1984)": {Type: "movie", Title: "Dune", Year: 1984},
		"tmdb tv 1396":      {Type: "tv", TMDBID: 1396},
		"https://www.themoviedb.org/movie/603-the-matrix": {Type: "movie", TMDBID: 603},
		"search blade runner":                             {Query: "blade runner"},
	} {
		if got, err := Parse(j, in); err != nil || !reflect.DeepEqual(got, want) {
			t.Error(in, got, err)
		}
	}
}

func TestMatchRuntimes(t *testing.T) {
	var eps []tmdb.Episode
	for i, m := range []int{42, 58, 44, 51, 43, 60} {
		eps = append(eps, tmdb.Episode{Number: i + 1, Runtime: m})
	}
	if start, sure := matchRuntimes(files(44, 51, 43), eps, []int{0, 1, 2}); start != 3 || !sure {
		t.Error(start, sure)
	}
	// equal lengths say nothing
	if _, sure := matchRuntimes(files(50, 50, 50), seasonOf(9, 50), []int{0, 1, 2}); sure {
		t.Error("sure without evidence")
	}
}
