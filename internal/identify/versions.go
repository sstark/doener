package identify

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/media"
	"github.com/sstark/doener/internal/wikidata"
)

// versionTitles returns the titles that are versions of the movie.
func versionTitles(j *job.Job, id *job.Identity) (files []job.File) {
	if id == nil || id.Type != "movie" {
		return nil
	}
	for _, f := range j.Files {
		switch id.Items[f.Title].Role {
		case job.RoleMain, job.RoleVersion, job.RoleDrop:
			files = append(files, f)
		}
	}
	return files
}

// sameVideo: two titles of a Blu-ray that play the same clips and differ only
// in their tracks. On DVDs segments are numbered per title and say nothing.
func sameVideo(j *job.Job, a, b job.File) bool {
	return strings.Contains(j.DiscType, "Blu-ray") && a.Segments != "" && a.Segments == b.Segments && math.Abs(a.Seconds-b.Seconds) <= 1
}

func audioLanguages(f job.File) (out []string) {
	for _, a := range f.Audio {
		if a.Language != "" && !slices.Contains(out, a.Language) {
			out = append(out, a.Language)
		}
	}
	return out
}

func languageNames(codes []string) string {
	var names []string
	for _, l := range codes {
		names = append(names, media.LanguageName(l))
	}
	return cmp.Or(strings.Join(names, ", "), "in an unknown language")
}

// dropVariants leaves out versions with the same video as another one that has
// more of the usual languages and lacks none of them.
func dropVariants(j *job.Job, id *job.Identity, c config.Languages) {
	useful := func(f job.File) (out []string) {
		for _, l := range audioLanguages(f) {
			if slices.Contains(wantedLanguages(id, c), l) {
				out = append(out, l)
			}
		}
		return out
	}
	files := versionTitles(j, id)
	for _, f := range files {
		for _, better := range files {
			item, other := id.Items[f.Title], id.Items[better.Title]
			have, more := useful(f), useful(better)
			if item.Role == job.RoleDrop || other.Role == job.RoleDrop || !sameVideo(j, f, better) || len(more) <= len(have) ||
				slices.ContainsFunc(have, func(l string) bool { return !slices.Contains(more, l) }) {
				continue
			}
			if item.Role == job.RoleMain {
				other.Role = job.RoleMain
				id.Items[better.Title] = other
			}
			id.Items[f.Title] = job.Item{Role: job.RoleDrop, Version: cmp.Or(item.Version, item.Title),
				Why: fmt.Sprintf("same video as title %d, but audio only %s", better.Title, languageNames(audioLanguages(f)))}
		}
	}
}

// cuts looks up the names of the versions. They are nice to have, so errors
// are ignored.
func (x *Identifier) cuts(ctx context.Context, j *job.Job, id *job.Identity) {
	files := versionTitles(j, id)
	if x.Cuts == nil || id.TMDBID == 0 || j.Decision.Versions != nil ||
		!slices.ContainsFunc(files, func(f job.File) bool { return math.Abs(f.Seconds-files[0].Seconds) > 60 }) {
		return
	}
	cuts, err := x.Cuts.Cuts(ctx, id.TMDBID)
	if err != nil {
		log.Printf("%s: Wikidata: %v", j.ID, err)
	}
	nameCuts(j, id, cuts)
}

// nameCuts names the versions by their running time, if only one cut fits.
func nameCuts(j *job.Job, id *job.Identity, cuts []wikidata.Cut) {
	for _, f := range versionTitles(j, id) {
		item := id.Items[f.Title]
		var names []string
		for _, c := range cuts {
			if math.Abs(f.Seconds/60-c.Minutes) <= 1.5 && !slices.Contains(names, c.Name) {
				names = append(names, c.Name)
			}
		}
		if item.Title == "" && len(names) == 1 {
			item.Title = strings.ToUpper(names[0][:1]) + names[0][1:]
			id.Items[f.Title] = item
		}
	}
}

// compared tells how a version relates to the official running time.
func compared(f job.File, id *job.Identity) string {
	if id.Runtime == 0 {
		return ""
	}
	diff := f.Seconds/60 - float64(id.Runtime)
	switch {
	case runtimeDiff(f.Seconds, id.Runtime)*float64(id.Runtime) <= 1.5:
		return "the official running time"
	case diff > 0:
		return fmt.Sprintf("%.0f min longer than the official running time", diff)
	}
	return fmt.Sprintf("%.0f min shorter than the official running time", -diff)
}

// askVersions asks which cut to keep if there are several. With a single one,
// there is no question.
func askVersions(j *job.Job, id *job.Identity) *job.Question {
	files := slices.DeleteFunc(versionTitles(j, id), func(f job.File) bool { return id.Items[f.Title].Role == job.RoleDrop })
	if len(files) < 2 {
		for t, item := range id.Items {
			if item.Role == job.RoleMain {
				item.Version = cmp.Or(item.Version, item.Title)
				item.Title = "" // there is nothing to tell apart
				id.Items[t] = item
			}
		}
		return nil
	}
	allSame := !slices.ContainsFunc(files, func(f job.File) bool { return !sameVideo(j, f, files[0]) })
	var choices []job.Choice
	var all []job.Version
	for i, f := range files {
		item := id.Items[f.Title]
		all = append(all, job.Version{Title: f.Title, Name: item.Title})
		parts := []string{(time.Duration(f.Seconds) * time.Second).String()}
		if item.Title != "" {
			parts = append(parts, item.Title)
		}
		if s := compared(f, id); s != "" && !allSame {
			parts = append(parts, s)
		}
		if k := slices.IndexFunc(files[:i], func(o job.File) bool { return sameVideo(j, f, o) }); k >= 0 && !allSame {
			parts = append(parts, fmt.Sprintf("same video as number %d", k+1))
		}
		if len(f.Audio) > 0 {
			parts = append(parts, "audio "+languageNames(audioLanguages(f)))
		}
		if len(f.Subtitles) > 0 && slices.ContainsFunc(files, func(o job.File) bool { return !slices.Equal(o.Subtitles, f.Subtitles) }) {
			parts = append(parts, "subtitles "+languageNames(f.Subtitles))
		}
		parts = append(parts, fmt.Sprintf("%d chapters", f.Chapters), fmt.Sprintf("%.1f GB", float64(f.Size)/1e9), fmt.Sprintf("title %d", f.Title))
		choices = append(choices, job.Choice{Label: strings.Join(parts, "; "),
			Decision: job.Decision{Versions: []job.Version{{Title: f.Title}}}})
	}
	choices = append(choices, job.Choice{Label: "Keep all of them", Decision: job.Decision{Versions: all}})
	note := ""
	if allSame {
		note = " They have the same video and differ only in audio and subtitles."
	}
	return ask(job.AskVersions, fmt.Sprintf("%s (%d) is on this disc in %d versions.%s Which one do you want to keep?\n"+
		"The others will be deleted from the staging area once the movie is in the library.\n"+
		"To name a version in its file name, e.g. number 2: keep 1, 2=Uncut", id.Title, id.Year, len(files), note), choices...)
}

// keepVersions applies the answer to the identity.
func keepVersions(j *job.Job, id *job.Identity, keep []job.Version) {
	kept := false
	for _, f := range versionTitles(j, id) {
		old := id.Items[f.Title]
		item := job.Item{Role: job.RoleDrop}
		if i := slices.IndexFunc(keep, func(v job.Version) bool { return v.Title == f.Title }); i >= 0 {
			item = job.Item{Role: job.RoleVersion, Title: keep[i].Name}
			if !kept {
				item.Role = job.RoleMain
			}
			kept = true
		}
		item.Version = cmp.Or(old.Version, old.Title)
		id.Items[f.Title] = item
	}
}

// Reopen asks again about versions and languages, as long as nothing was done
// with the answer. If that isn't possible, the job is left as it was.
func Reopen(j *job.Job, c config.Languages) error {
	switch {
	case j.State != job.Ready || j.Kind != job.Video || j.Identity == nil:
		return fmt.Errorf("job %s has no open question (it is %s)", j.ID, j.State)
	case j.Started || j.Progress != "":
		return fmt.Errorf("it is too late to change the answer for job %s, the encoding has started; see: doener undo --help", j.ID)
	}
	next, id := *j, *j.Identity
	next.AskAll = true
	next.Decision.Versions, next.Decision.Languages, id.Languages = nil, nil, nil
	id.Items = maps.Clone(id.Items)
	files := versionTitles(j, &id)
	best := assignMovie(files, id.Runtime)
	for _, f := range files {
		item := job.Item{Role: job.RoleVersion, Title: id.Items[f.Title].Version}
		if best[f.Title].Role == job.RoleMain {
			item.Role = job.RoleMain
		}
		id.Items[f.Title] = item
	}
	q := followUp(&next, &id, c)
	if q == nil {
		return fmt.Errorf("there is nothing to choose for job %s", j.ID)
	}
	next.Identity, next.Question, next.State = &id, q, job.NeedsInput
	next.Error, next.Attempts, next.RetryAt = "", 0, time.Time{}
	*j = next
	return nil
}

// parseVersions understands "1, 2=Director's Cut". The numbers are those of the
// choices, as in a plain answer, not of the titles.
func parseVersions(j *job.Job, text string) (out []job.Version, err error) {
	for part := range strings.SplitSeq(text, ",") {
		number, name, _ := strings.Cut(part, "=")
		n, err := strconv.Atoi(strings.TrimSpace(number))
		if err != nil {
			return nil, fmt.Errorf("I don't understand %q", strings.TrimSpace(part))
		}
		if n < 1 || n > len(j.Question.Choices) || len(j.Question.Choices[n-1].Decision.Versions) != 1 {
			return nil, fmt.Errorf("number %d is not one of the versions", n)
		}
		v := j.Question.Choices[n-1].Decision.Versions[0]
		if slices.ContainsFunc(out, func(o job.Version) bool { return o.Title == v.Title }) {
			return nil, fmt.Errorf("number %d is there twice", n)
		}
		v.Name = strings.TrimSpace(name)
		out = append(out, v)
	}
	return out, nil
}
