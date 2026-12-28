package identify

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/tmdb"
)

// A season in which every episode has two guest stars of its own, and every
// other one the same director.
func credited(n int) (eps []tmdb.Episode) {
	word := []string{"", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight"}
	for i := 1; i <= n; i++ {
		eps = append(eps, tmdb.Episode{Number: i,
			Crew:   []tmdb.Person{{Name: "Every Time", Job: "Writer"}, {Name: []string{"Even Steven", "Odd Todd"}[i%2], Job: "Director"}},
			Guests: []tmdb.Person{{Name: "Guest " + word[i]}, {Name: "Visitor " + word[i]}}})
	}
	return eps
}

func TestJudge(t *testing.T) {
	people := newCast(credited(8))
	in := func(e int) (names []string) { // what is read in the credits of an episode
		for name, episodes := range people.roles {
			if episodes[e] != "" {
				names = append(names, name)
			}
		}
		return names
	}
	vote := func(e int, share float64) map[int]float64 { return map[int]float64{e: share} }
	for name, c := range map[string]struct {
		clues []clues
		want  string
	}{
		"right":           {[]clues{{filed: []int{1}, people: in(1)}, {title: 1, filed: []int{2}, people: in(2), votes: vote(2, 1)}}, "confirmed, confirmed"},
		"swapped":         {[]clues{{filed: []int{1}, people: in(2)}, {title: 1, filed: []int{2}, people: in(1)}}, "looks like 2, looks like 1"},
		"shifted":         {[]clues{{filed: []int{1}, votes: vote(2, 1)}, {title: 1, filed: []int{2}, votes: vote(3, 0.8)}}, "looks like 2, looks like 3"},
		"nothing":         {[]clues{{filed: []int{1}}}, "unclear"},
		"divided votes":   {[]clues{{filed: []int{1}, votes: map[int]float64{1: 0.6, 2: 0.4}}}, "unclear"},
		"one guest star":  {[]clues{{filed: []int{1}, people: []string{"Guest Two"}}}, "unclear"},
		"only everybody":  {[]clues{{filed: []int{1}, people: []string{"Every Time"}}}, "unclear"},
		"contradiction":   {[]clues{{filed: []int{1}, people: in(1), votes: vote(2, 1)}}, "unclear"},
		"double":          {[]clues{{filed: []int{1, 2}, people: slices.Concat(in(1), in(2))}}, "confirmed"},
		"not in TMDB":     {[]clues{{filed: []int{9}, votes: vote(3, 1)}}, "looks like 3"},
		"by the other":    {[]clues{{filed: []int{1}, people: in(1)}, {title: 1, filed: []int{2}, votes: map[int]float64{2: 0.6, 1: 0.4}}}, "confirmed, confirmed"},
		"twice, only one": {[]clues{{filed: []int{1}, people: in(1)}, {title: 1, filed: []int{2}, people: in(1)}}, "confirmed, looks like 1"},
	} {
		var got []string
		for _, r := range judge(c.clues, people) {
			s := string(r.Result)
			if r.Result == Contradicted {
				s = fmt.Sprintf("looks like %d", r.Looks)
			}
			got = append(got, s)
			if len(r.Why) == 0 {
				t.Errorf("%s: no reason", name)
			}
		}
		if s := strings.Join(got, ", "); s != c.want {
			t.Errorf("%s: want %s, got %s", name, c.want, s)
		}
	}
}

// Some episodes have the whole crew in TMDB, most don't.
func TestJudgeCrew(t *testing.T) {
	eps := credited(8)
	names := []string{"Guest One", "Visitor One"}
	for _, n := range []string{"Runner", "Driver", "Painter", "Plumber"} {
		eps[7].Crew = append(eps[7].Crew, tmdb.Person{Name: "Some " + n, Job: "Visual Effects"})
		names = append(names, "Some "+n)
	}
	if r := judge([]clues{{filed: []int{1}, people: names}}, newCast(eps))[0]; r.Result != Confirmed {
		t.Errorf("%+v", r)
	}
}

// Every disc has a title 0.
func TestJudgeSeveralDiscs(t *testing.T) {
	people := newCast(credited(8))
	got := judge([]clues{{filed: []int{1}, people: []string{"Guest One", "Visitor One"}}, {filed: []int{2}, people: []string{"Guest Three", "Visitor Three"}}}, people)
	if got[0].Result != Confirmed || got[1].Result != Contradicted || got[1].Looks != 3 {
		t.Errorf("%+v", got)
	}
}

func TestSeasons(t *testing.T) {
	disc := func(id string, show, season, episode int) *job.Job {
		return &job.Job{ID: id, Files: []job.File{{}}, Identity: &job.Identity{Type: "tv", Title: fmt.Sprint("Show ", show), TMDBID: show, Season: season,
			Items: map[int]job.Item{0: {Role: job.RoleEpisode, Episodes: []int{episode}}}}}
	}
	var got []string
	for _, s := range Seasons([]*job.Job{disc("a", 2, 1, 1), disc("b", 1, 2, 4), disc("c", 1, 2, 1), disc("d", 1, 1, 9)}) {
		ids := ""
		for _, j := range s {
			ids += j.ID
		}
		got = append(got, ids)
	}
	if s := strings.Join(got, " "); s != "d cb a" {
		t.Error(s)
	}
}

// If TMDB doesn't know the guest stars of an episode, recurring ones must not
// make it look like another.
func TestJudgeWithoutCredits(t *testing.T) {
	eps := credited(8)
	eps[0].Crew, eps[0].Guests = nil, nil
	people := newCast(eps)
	r := judge([]clues{{filed: []int{1}, people: []string{"Guest Two", "Visitor Two"}}}, people)[0]
	if r.Result != Unclear || !strings.Contains(strings.Join(r.Why, " "), "hardly any credits") {
		t.Errorf("%+v", r)
	}
}

func TestFindNames(t *testing.T) {
	var eps []tmdb.Episode
	names := []string{"D.B. Weiss", "Aidan Gillen", "Roxanne McKee", "Dáire Mac an t-Saoir", "Ian McElhinney", "Cher"}
	for i, n := range names {
		eps = append(eps, tmdb.Episode{Number: i, Guests: []tmdb.Person{{Name: n}}})
	}
	c := newCast(eps)
	for text, want := range map[string]string{
		"DAVID BENIOFF & D. B. WEISS":             "D.B. Weiss",
		"Directed by\nROXANNE Mc KEE":             "Roxanne McKee",
		"DAIRE MAC AN T-SAOR":                     "Dáire Mac an t-Saoir",
		"Ian McEIhinney as Ser Barristan":         "Ian McElhinney", // a misread letter
		"AIDAN\nGILLEN":                           "",
		"AIDAN GILLIAM":                           "",
		"CHERYL CHER JONES":                       "",
		"CHER":                                    "Cher",
		"-\n\nADRIAN DUNBAR, AIDEN GILLEN, NOONE": "Aidan Gillen",
	} {
		if got := strings.Join(c.find(text), "|"); got != want {
			t.Errorf("%q: want %q, got %q", text, want, got)
		}
	}
}

func TestWithLost(t *testing.T) {
	j := &job.Job{Identity: &job.Identity{Type: "tv", Absent: map[int][]int{1: {2}, 3: {}}}}
	for _, title := range []int{4, 3, 1} { // unknown, an extra, an episode
		j.Warnings = append(j.Warnings, job.MissingWarning(title, 3000))
	}
	var got []string
	for _, c := range withLost(j, []Check{{Title: 0, Episodes: []int{1}, Result: Confirmed}, {Title: 2, Episodes: []int{3}, Result: Unclear}}) {
		got = append(got, fmt.Sprint(c.Title, c.Episodes, c.Result))
	}
	if s := strings.Join(got, ", "); s != "0 [1]confirmed, 1 [2]missing, 2 [3]unclear, 4 []missing" {
		t.Error(s)
	}
}
