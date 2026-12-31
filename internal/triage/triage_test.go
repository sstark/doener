package triage

import (
	"strings"
	"testing"

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/record"
)

type line = map[string]any

func search(query, results string) record.Exchange {
	return record.Exchange{URL: "https://api/3/search/movie?query=" + query, Status: 200, Response: `{"results":[` + results + `]}`}
}

func TestJudge(t *testing.T) {
	movie := func(id int, source string) *job.Identity {
		return &job.Identity{Type: "movie", TMDBID: id, Title: "Dune", Year: 1984, Source: source}
	}
	show := func(source string, eps ...int) *job.Identity {
		i := &job.Identity{Type: "tv", TMDBID: 7, Title: "The Knick", Season: 1, Source: source, Items: map[int]job.Item{9: {Role: job.RoleExtra}}}
		for t, e := range eps {
			i.Items[t] = job.Item{Role: job.RoleEpisode, Episodes: []int{e}}
		}
		return i
	}
	album := func(release, group, source string) *job.Identity {
		return &job.Identity{Type: "music", Title: "One", Source: source, Album: &job.AlbumIdentity{Artist: "Duo", ReleaseID: release, GroupID: group}}
	}
	choice := func(d job.Decision) job.Choice { return job.Choice{Decision: d} }
	files := &job.Job{Files: []job.File{{Title: 0, Seconds: 1800}, {Title: 1, Seconds: 1800}}}
	auto := func(id *job.Identity, q *job.Question) line { return line{"job": files, "identity": id, "question": q} }
	dune := Expected{Problem: Title, Type: "movie", TMDBID: 1}
	eps := Expected{Problem: Episodes, Type: "tv", TMDBID: 7, Season: 1, Episodes: map[int][]int{0: {3}, 1: {4}, 9: {}}}
	cd := Expected{Problem: Title, Type: "music", Release: "r1", Group: "g1"}
	season := func(runtime string) record.Exchange {
		return record.Exchange{URL: "https://api/3/tv/7/season/1?language=de", Status: 200,
			Response: `{"episodes":[{"episode_number":3,"runtime":` + runtime + `},{"episode_number":4,"runtime":30}]}`}
	}

	for name, c := range map[string]struct {
		x       Expected
		entries []line
		web     []record.Exchange
		makemkv string
		job     job.Job
		whose   string
		text    string // in the reason or the notes
	}{
		"nothing recorded": {x: dune, whose: Unclear},
		"bad search": {x: dune, entries: []line{auto(nil, &job.Question{})}, web: []record.Exchange{search("DN84", "")},
			whose: Doener, text: `not found by the search for movie "DN84" (0 results)`},
		"bad ranking": {x: dune, entries: []line{auto(movie(2, "label and running time"), nil)}, web: []record.Exchange{search("dune", `{"id":2},{"id":1}`)},
			whose: Doener, text: "at position 2 of 2"},
		"asked with the right choice": {x: dune, entries: []line{auto(nil, &job.Question{Choices: []job.Choice{choice(job.Decision{Type: "tv", TMDBID: 1}),
			choice(job.Decision{Type: "movie", TMDBID: 1})}})}, whose: Intended, text: "number 2 of 2"},
		"TheDiscDB is wrong": {x: dune, entries: []line{auto(movie(2, "TheDiscDB"), nil)}, whose: Database, text: "TheDiscDB has"},
		"no entry":           {x: Expected{Problem: Asked, NoEntry: true}, entries: []line{auto(nil, &job.Question{})}, whose: Database},
		"no entry, but something else taken": {x: Expected{Problem: Title, NoEntry: true}, entries: []line{auto(movie(2, "label and running time"), nil)},
			whose: Doener, text: "instead of asking"},
		"no key": {x: dune, entries: []line{auto(nil, &job.Question{Text: "What? (There is no TMDB key configured)"})}, whose: Setup},
		"corrected by the user": {x: dune, entries: []line{auto(movie(2, "label and running time"), nil),
			{"job": &job.Job{Decision: job.Decision{Type: "movie", TMDBID: 1}}, "identity": movie(1, "your answer")}}, whose: Doener},
		"was right": {x: dune, entries: []line{auto(movie(1, "label and running time"), nil)}, whose: Unclear, text: "by itself"},
		"offline": {x: dune, entries: []line{{"job": files, "error": "no route"}}, web: []record.Exchange{{URL: "https://api/x", Error: "no route"}},
			whose: Setup, text: "api: 1 of 1 requests failed"},
		"offline at first": {x: dune, entries: []line{auto(movie(2, "TheDiscDB"), nil), {"job": files, "error": "no route"}}, whose: Database},

		"wrong episodes":        {x: eps, entries: []line{auto(show("disc order", 1, 2), nil)}, web: []record.Exchange{season("30")}, whose: Doener, text: "episodes 1–2"},
		"wrong running times":   {x: eps, entries: []line{auto(show("running times", 1, 2), nil)}, web: []record.Exchange{season("60")}, whose: Doener, text: "TMDB may be wrong: title 0"},
		"episodes in TheDiscDB": {x: eps, entries: []line{auto(show("TheDiscDB", 1, 2), nil)}, whose: Database},
		"right episodes":        {x: eps, entries: []line{auto(show("disc order", 3, 4), nil)}, whose: Unclear, text: "by itself"},
		"right proposal": {x: eps, entries: []line{auto(nil, &job.Question{Kind: job.AskEpisodes, Choices: []job.Choice{
			choice(job.Decision{Episodes: map[int][]int{0: {3}, 1: {4}, 9: {job.LeaveOut}}})}})}, whose: Intended},

		"other album": {x: cd, entries: []line{auto(album("r2", "g2", "CD-Text"), nil)},
			web: []record.Exchange{{URL: "https://mb/release?query=x", Status: 200, Response: `{"id":"r1"}`}}, whose: Doener, text: "had found the right one"},
		"other edition": {x: cd, entries: []line{auto(album("r2", "g1", "disc ID"), nil)}, whose: Intended, text: "edition"},
		"disc ID":       {x: cd, entries: []line{auto(album("r2", "g2", "disc ID"), nil)}, whose: Database, text: "MusicBrainz has"},

		"music by its type": {x: Expected{Problem: Kind, Audiobook: true}, entries: []line{auto(album("r1", "g1", "disc ID"), nil)}, whose: Database, text: "took it for music"},
		"music by its text": {x: Expected{Problem: Kind, Audiobook: true}, entries: []line{auto(album("", "", "CD-Text"), nil)}, whose: Doener, text: "genre"},
		"music like disc 1": {x: Expected{Problem: Kind, Audiobook: true}, entries: []line{{"job": files, "identity": album("", "", "CD-Text"),
			"related": []*job.Job{{Identity: album("", "", "CD-Text")}}}}, whose: Intended, text: "another disc"},
		"music is right": {x: Expected{Problem: Kind}, entries: []line{auto(album("", "", "CD-Text"), nil)}, whose: Unclear, text: "by itself"},

		"dirty":     {x: Expected{Problem: Rip}, makemkv: `MSG:2003,0,3,"Error 'x' occurred while reading '/a' at offset '1'"` + "\n", whose: Disc, text: "1 messages"},
		"license":   {x: Expected{Problem: Rip}, job: job.Job{Error: "MakeMKV registration or version has expired"}, whose: Disc},
		"other rip": {x: Expected{Problem: Rip}, job: job.Job{Error: "bang"}, whose: Unclear, text: "bang"},
		"encoding":  {x: Expected{Problem: Encode}, job: job.Job{Error: "bang"}, whose: Unclear, text: "bang"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			_, s := record.New(dir, "", nil).Open(t.Context(), "261231-0001")
			for _, e := range c.entries {
				s.Add(record.Identify, e)
			}
			for _, w := range c.web {
				s.Add(record.HTTP, w)
			}
			s.Text(record.MakeMKV, c.makemkv)
			s.Close()
			f := Judge(&c.job, record.Dir(dir, "261231-0001"), c.x)
			all := f.Why + "\n" + strings.Join(f.Notes, "\n")
			if f.Whose != c.whose || !strings.Contains(all, c.text) {
				t.Errorf("want %s, %q; got %s: %s", c.whose, c.text, f.Whose, all)
			}
		})
	}
}
