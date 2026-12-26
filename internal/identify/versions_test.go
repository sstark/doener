package identify

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/discdb"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/wikidata"
)

// variants is a Blu-ray with the same video twice, in these languages.
func variants(a, b string) (*job.Job, *job.Identity) {
	j := &job.Job{Kind: job.Video, State: job.Ripped, DiscType: "Blu-ray disc"}
	for i, langs := range []string{a, b} {
		f := job.File{Title: i + 1, Seconds: 10143, Segments: "135"}
		for l := range strings.FieldsSeq(langs) {
			f.Audio = append(f.Audio, job.Audio{Language: l})
		}
		j.Files = append(j.Files, f)
	}
	return j, &job.Identity{Type: "movie", TMDBID: 1, Title: "Interstellar", Year: 2014, Runtime: 169, Original: "en", Items: assignMovie(j.Files, 169)}
}

func TestVariants(t *testing.T) {
	c := config.Languages{MaxAudio: 4, Usual: []string{"de", "en"}}
	j, id := variants("en en ja", "en en de de es")
	if q := followUp(j, id, c); q != nil || id.Items[1].Role != job.RoleDrop || id.Items[1].Why == "" || id.Items[2].Role != job.RoleMain {
		t.Errorf("%+v %+v", q, id.Items)
	}
	// It can still be asked.
	j.Identity, j.State = id, job.Ready
	if err := Reopen(j, c); err != nil || len(j.Question.Choices) != 3 || !strings.Contains(j.Question.Text, "same video") ||
		!strings.Contains(j.Question.Choices[1].Label, "audio English, German, Spanish") {
		t.Errorf("%+v %v", j.Question, err)
	}
	// Neither is better, or the original language would be lost.
	for _, langs := range [][3]string{{"en", "en", "en"}, {"en ja", "de", "en"}, {"ja", "de", "ja"}, {"fr", "es", "en"}} {
		j, id := variants(langs[0], langs[1])
		id.Original = langs[2]
		if q := followUp(j, id, c); q == nil || len(q.Choices) != 3 {
			t.Error(langs, q)
		}
	}
	// On DVDs segments say nothing.
	j, id = variants("en", "en de")
	j.DiscType = "DVD disc"
	if q := followUp(j, id, c); q == nil {
		t.Error("chose by itself on a DVD")
	}
}

func TestVersionLabels(t *testing.T) {
	j := &job.Job{Kind: job.Video, Files: files(110.3, 132.8)}
	id := &job.Identity{Type: "movie", TMDBID: 101, Title: "Léon", Runtime: 110, Items: assignMovie(j.Files, 110)}
	q := askVersions(j, id)
	if a, b := q.Choices[0].Label, q.Choices[1].Label; !strings.Contains(a, "the official running time") || !strings.Contains(b, "23 min longer than the official") {
		t.Error(a, b)
	}
	nameCuts(j, id, []wikidata.Cut{{Minutes: 110, Name: "theatrical version"}, {Minutes: 133, Name: "extended cut"}, {Minutes: 200, Name: "other cut"}})
	if q = askVersions(j, id); !strings.Contains(q.Choices[1].Label, "Extended cut") || q.Choices[2].Decision.Versions[0].Name != "Theatrical version" {
		t.Errorf("%+v", q)
	}
}

func TestMovieItems(t *testing.T) {
	j, _ := variants("en ja", "en de")
	j.Files = append(j.Files, job.File{Title: 3, Seconds: 10100, Segments: "9"})
	items := movieItems(j, &discdb.Disc{Title: "Interstellar", Matches: map[int]discdb.Match{1: {Type: "MainMovie", Name: "Interstellar"}}})
	if items[1].Role != job.RoleVersion || items[2].Role != job.RoleMain || items[2].Title != "" || items[3].Role != job.RoleSkip {
		t.Errorf("%+v", items)
	}
}

func TestUsualLanguages(t *testing.T) {
	c := config.Languages{MaxAudio: 4, Usual: []string{"de", "en"}, OnlyUsual: true}
	for _, x := range []struct{ audio, original, want string }{
		{"en de fr it", "en", "de en"},
		{"en de fr ja", "ja", "de en ja"},
		{"en de", "en", ""},  // nothing to remove
		{"fr it", "ja", ""},  // none of them
		{"en de fr", "", ""}, // fr may be the original
		{"de zh fr", "cn", "de en yue zh"},
		{"en de fr it es", "", "?"},
	} {
		j, id := variants(x.audio, "")
		j.Files = j.Files[:1]
		id.Items, id.Original = assignMovie(j.Files, 169), x.original
		got := ""
		if q := followUp(j, id, c); q != nil {
			got = "?"
		} else {
			got = strings.Join(id.Languages, " ")
		}
		if got != x.want {
			t.Errorf("%+v: %s", x, got)
		}
	}
	// The user can still choose others.
	j, id := variants("en de fr", "")
	j.Files = j.Files[:1]
	id.Items = assignMovie(j.Files, 169)
	followUp(j, id, c)
	j.Identity, j.State = id, job.Ready
	if err := Reopen(j, c); err != nil || j.Question.Kind != job.AskLanguages || len(j.Question.Choices) != 2 {
		t.Errorf("%+v %v", j.Question, err)
	}
}

// "1" and "keep 1" are the same, whatever number the title has.
func TestKeepNumbers(t *testing.T) {
	j := &job.Job{Kind: job.Video, Files: files(132.8, 110.3)}
	j.Identity = &job.Identity{Type: "movie", TMDBID: 101, Title: "Léon", Runtime: 110, Items: assignMovie(j.Files, 110)}
	j.Question = askVersions(j, j.Identity)
	for i := range 2 {
		plain, err := Parse(j, strconv.Itoa(i+1))
		keep, err2 := Parse(j, "keep "+strconv.Itoa(i+1))
		if err != nil || err2 != nil || !reflect.DeepEqual(plain, keep) {
			t.Error(plain, keep, err, err2)
		}
	}
	d, err := Parse(j, "keep 2=Short, 1")
	if err != nil || !reflect.DeepEqual(d.Versions, []job.Version{{Title: j.Files[1].Title, Name: "Short"}, {Title: j.Files[0].Title}}) {
		t.Error(d, err)
	}
}
