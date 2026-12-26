package identify

import (
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/media"
)

// followUp applies what the user said about the details and asks what is left to decide once the work itself is known: which
// versions of a movie, and which languages if there are very many. Unless the
// user wants to be asked, versions and languages of no use are left out.
func followUp(j *job.Job, id *job.Identity, c config.Languages) *job.Question {
	if j.Decision.Part != nil && id.Type == "movie" {
		applyPart(j, id, *j.Decision.Part)
	}
	if j.Decision.Versions != nil {
		keepVersions(j, id, j.Decision.Versions)
	} else {
		if !j.AskAll {
			dropVariants(j, id, c)
		}
		if q := askVersions(j, id); q != nil {
			return q
		}
	}
	return askLanguages(j, id, c)
}

// audio sums up the audio tracks per language, over all files to be filed.
func audio(j *job.Job, id *job.Identity) map[string]job.Audio {
	sum := map[string]job.Audio{}
	for _, f := range j.Files {
		if role := id.Items[f.Title].Role; role == job.RoleSkip || role == job.RoleDrop {
			continue
		}
		for _, a := range f.Audio {
			if a.Language != "" {
				s := sum[a.Language]
				s.Bytes += a.Bytes
				sum[a.Language] = s
			}
		}
	}
	return sum
}

// wantedLanguages are the usual ones and the original one.
func wantedLanguages(id *job.Identity, c config.Languages) []string {
	out := slices.Clone(c.Usual)
	original := []string{id.Original}
	if id.Original == "cn" { // TMDB's own code for Cantonese
		original = []string{"yue", "zh"}
	}
	for _, l := range original {
		if l != "" && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

func askLanguages(j *job.Job, id *job.Identity, c config.Languages) *job.Question {
	if j.Decision.Languages != nil {
		id.Languages = j.Decision.Languages
		return nil
	}
	found := audio(j, id)
	if j.Kind != job.Video || len(id.Languages) > 0 {
		return nil
	}
	wanted := wantedLanguages(id, c)
	kept := 0
	for l := range found {
		if slices.Contains(wanted, l) {
			kept++
		}
	}
	switch superfluous := kept > 0 && kept < len(found); {
	case superfluous && j.AskAll:
	case superfluous && c.OnlyUsual && id.Original != "":
		id.Languages = wanted // also right for further discs, which may have others
		return nil
	case c.MaxAudio <= 0 || len(found) <= c.MaxAudio:
		return nil
	}
	codes := slices.Sorted(maps.Keys(found))
	var list, usual []string
	for _, l := range codes {
		s := fmt.Sprintf("%s (%s", media.LanguageName(l), l)
		if b := found[l].Bytes; b > 0 {
			s += fmt.Sprintf(", %.1f GB", float64(b)/1e9)
		}
		list = append(list, s+")")
		if slices.Contains(wanted, l) {
			usual = append(usual, l)
		}
	}
	var choices []job.Choice
	if len(usual) > 0 && len(usual) < len(codes) {
		var names []string
		for _, l := range usual {
			names = append(names, media.LanguageName(l))
		}
		choices = append(choices, job.Choice{Label: "Keep " + strings.Join(names, ", "), Decision: job.Decision{Languages: usual}})
	}
	choices = append(choices, job.Choice{Label: "Keep all of them", Decision: job.Decision{Languages: []string{job.AllLanguages}}})
	return ask(job.AskLanguages, fmt.Sprintf("There is audio in %d languages. Which do you want to keep? Subtitles are all kept.\n%s",
		len(codes), strings.Join(list, ", ")), choices...)
}

// earlierLanguages reuses the answer for another disc of the same show.
func (x *Identifier) earlierLanguages(j *job.Job, id *job.Identity) {
	if id.Type != "tv" || id.TMDBID == 0 || j.Decision.Languages != nil {
		return
	}
	jobs, err := x.Store.List()
	if err != nil {
		log.Print(err)
	}
	for _, o := range jobs {
		if i := o.Identity; o.ID != j.ID && i != nil && i.Type == "tv" && i.TMDBID == id.TMDBID && len(i.Languages) > 0 {
			id.Languages = i.Languages
		}
	}
}

func parseLanguages(j *job.Job, text string) ([]string, error) {
	found := audio(j, j.Identity)
	var out []string
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' }) {
		l := media.Language(strings.ToLower(part))
		if _, ok := found[l]; !ok {
			return nil, fmt.Errorf("there is no audio in %q", part)
		}
		out = append(out, l)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("write it as: keep de, en")
	}
	return out, nil
}
