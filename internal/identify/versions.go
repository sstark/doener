package identify

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"git.home/seb/doener/internal/config"
	"git.home/seb/doener/internal/job"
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

// askVersions asks which cut to keep if there are several. With a single one,
// there is no question.
func askVersions(j *job.Job, id *job.Identity) *job.Question {
	files := versionTitles(j, id)
	if len(files) < 2 {
		for t, item := range id.Items {
			if item.Role == job.RoleMain {
				item.Title = "" // there is nothing to tell apart
				id.Items[t] = item
			}
		}
		return nil
	}
	var choices []job.Choice
	var all []job.Version
	for _, f := range files {
		item := id.Items[f.Title]
		v := job.Version{Title: f.Title, Name: item.Title}
		all = append(all, v)
		label := fmt.Sprintf("Title %d: %s, %d chapters, %.1f GB", f.Title,
			(time.Duration(f.Seconds) * time.Second).String(), f.Chapters, float64(f.Size)/1e9)
		if item.Title != "" {
			label += ", " + item.Title
		}
		if item.Role == job.RoleMain && id.TMDBID != 0 {
			label += " (closest to the official running time)"
		}
		choices = append(choices, job.Choice{Label: label, Decision: job.Decision{Versions: []job.Version{{Title: f.Title}}}})
	}
	choices = append(choices, job.Choice{Label: "Keep all of them", Decision: job.Decision{Versions: all}})
	return ask(job.AskVersions, fmt.Sprintf("%s (%d) is on this disc in %d versions. Which one do you want to keep?\n"+
		"The others will be deleted from the staging area once the movie is in the library.", id.Title, id.Year, len(files)), choices...)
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

// parseVersions understands "0, 2=Director's Cut".
func parseVersions(j *job.Job, text string) (out []job.Version, err error) {
	files := versionTitles(j, j.Identity)
	for part := range strings.SplitSeq(text, ",") {
		number, name, _ := strings.Cut(part, "=")
		var v job.Version
		if _, err := fmt.Sscanf(strings.TrimSpace(number)+"\n", "%d\n", &v.Title); err != nil {
			return nil, fmt.Errorf("I don't understand %q", strings.TrimSpace(part))
		}
		if !slices.ContainsFunc(files, func(f job.File) bool { return f.Title == v.Title }) {
			return nil, fmt.Errorf("title %d is not one of the versions", v.Title)
		}
		if slices.ContainsFunc(out, func(o job.Version) bool { return o.Title == v.Title }) {
			return nil, fmt.Errorf("title %d is there twice", v.Title)
		}
		v.Name = strings.TrimSpace(name)
		out = append(out, v)
	}
	return out, nil
}
