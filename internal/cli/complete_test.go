package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/sstark/doener/internal/job"
)

func TestCompletion(t *testing.T) {
	dir := t.TempDir()
	conf := dir + "/config.toml"
	if err := os.WriteFile(conf, []byte("state_dir = '"+dir+"/state'\nstaging_dir = '"+dir+"/staging'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := job.Open(dir + "/state")
	if err != nil {
		t.Fatal(err)
	}
	add := func(j job.Job) string {
		if err := s.Create(&j, dir+"/staging"); err != nil {
			t.Fatal(err)
		}
		return j.ID
	}
	movie := func(title string) *job.Identity { return &job.Identity{Type: "movie", Title: title, Year: 2010} }
	file := []job.File{{Title: 0, Audio: []job.Audio{{Language: "de"}, {Language: "en"}}}}
	done := add(job.Job{Kind: job.Video, State: job.Done, Identity: movie("Inception"), Files: file, LeftOut: []int{3}})
	ready := add(job.Job{Kind: job.Video, State: job.Prepared, Identity: movie("Heat"), Files: file})
	ripping := add(job.Job{Kind: job.Video, State: job.Ripping, Label: "LEON", Progress: "reading disc 5%"})
	langs := add(job.Job{Kind: job.Video, State: job.NeedsInput, Identity: movie("Dune"), Files: file,
		Question: &job.Question{Kind: job.AskLanguages, Text: "Which?", Choices: []job.Choice{{Label: "Keep German"}, {Label: "Keep all"}}}})

	versions := add(job.Job{Kind: job.Video, State: job.Ready, Files: []job.File{{Title: 1}, {Title: 2}},
		Identity: &job.Identity{Type: "movie", Title: "Brazil", Year: 1985, Items: map[int]job.Item{1: {Role: job.RoleDrop}, 2: {Role: job.RoleMain}}}})
	started := add(job.Job{Kind: job.Video, State: job.Ready, Label: "ALIEN", Started: true, Files: file})

	show := add(job.Job{Kind: job.Video, State: job.Done, Files: []job.File{{Title: 0}}, Identity: &job.Identity{Type: "tv", Title: "The Knick", TMDBID: 7, Season: 1,
		Items: map[int]job.Item{0: {Role: job.RoleEpisode, Episodes: []int{1}}}}})

	complete := func(args ...string) (values []string, text string) {
		var out bytes.Buffer
		root := rootCommand()
		root.SetOut(&out)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs(append([]string{"__complete", "--config", conf}, args...))
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		text = out.String()
		for line := range strings.Lines(text) {
			if !strings.HasPrefix(line, ":") {
				v, _, _ := strings.Cut(strings.TrimSpace(line), "\t")
				values = append(values, v)
			}
		}
		return values, text
	}
	for _, c := range []struct{ args, want string }{
		{"show|", show + " " + started + " " + versions + " " + langs + " " + ripping + " " + ready + " " + done},
		{"show|" + done + "|", ""},
		{"publish|", ready},
		{"undo|", show + " " + done},
		{"check-episodes|", ""},
		{"extras|", versions + " " + langs + " " + ready + " " + done},
		{"mitalles|", versions + " " + langs + " " + ready + " " + done},
		{"retry|", started + " " + versions + " " + langs + " " + ready},
		{"answer|", versions + " " + langs},
		{"answer|" + versions + "|", "1 2 3 all keep search movie park"},
		{"answer|" + started + "|", ""},
		{"answer|" + langs + "|", "1 2 all keep park"},
		{"answer|" + langs + "|keep|", "de en"},
		{"answer|" + langs + "|keep|de|", "en"},
		{"answer|" + ripping + "|", ""},
		{"status|--a", "--all"},
		{"config|", "init"},
	} {
		if got, text := complete(strings.Split(c.args, "|")...); strings.Join(got, " ") != c.want {
			t.Errorf("%s: want %q\n%s", c.args, c.want, text)
		}
	}
	if _, text := complete("show", ""); !strings.Contains(text, ripping+"\tLEON, ripping, reading disc 5%\n") {
		t.Error(text)
	}

	if _, text := complete("answer", versions, ""); !strings.Contains(text, "keep\tkeep several versions (keep 1, 3), or name one in its file name (keep 1, 2=Uncut)\n") {
		t.Error(text)
	}

	// Whole seasons can be checked.
	knick := func(season, disc int) string {
		return add(job.Job{Kind: job.Video, State: job.Prepared, Files: []job.File{{Title: 0, Name: "a.mkv"}}, Identity: &job.Identity{Type: "tv", Title: "The Knick", TMDBID: 7, Season: season, Disc: disc,
			Items: map[int]job.Item{0: {Role: job.RoleEpisode, Episodes: []int{2}}}}})
	}
	first, second, tenth := knick(1, 1), knick(1, 2), knick(10, 0)
	if _, text := complete("check-episodes", ""); !strings.HasPrefix(text, "The Knick, season 1\t2 jobs\n"+tenth+"\t") {
		t.Error(text)
	}
	a, err := newApp(conf)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		word   string
		season int
		want   string
	}{
		{"", -1, first + " " + second + " " + tenth},
		{"knick", -1, first + " " + second + " " + tenth},
		{"knick", 1, first + " " + second},
		{"the knick, season 1", -1, first + " " + second},
		{"the knick, season 1, disc 2", -1, second},
		{second, -1, second},
		{"knick", 3, "knick: nothing of season 3 in staging"},
		{show, -1, show + ": already published, and only jobs in staging are checked"},
		{ready, -1, ready + ": this is no show"},
	} {
		var words []string
		if c.word != "" {
			words = []string{c.word}
		}
		jobs, _, err := a.toCheck(words, c.season)
		var ids []string
		for _, j := range jobs {
			ids = append(ids, j.ID)
		}
		got := strings.Join(ids, " ")
		if err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("%s, %d: want %q, got %q", c.word, c.season, c.want, got)
		}
	}

	var out bytes.Buffer
	a.out = &out
	jobs, skipped, err := a.toCheck(nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	a.printPlan(jobs, skipped)
	if s := out.String(); !strings.HasPrefix(s, tenth+"  The Knick, season 10\nS10E02  title 0  a.mkv\n") ||
		!strings.Contains(s, "Left out: "+ripping+"  LEON: ") || !strings.Contains(s, "Files that would be checked: 1\n") {
		t.Error(s)
	}

	// Titles are as good as IDs.
	if j, err := s.Find("incep"); err != nil || j.ID != done {
		t.Error(j, err)
	}
	if _, err := s.Find("(2010)"); err == nil || !strings.Contains(err.Error(), "matches 3 jobs") {
		t.Error(err)
	}
}
