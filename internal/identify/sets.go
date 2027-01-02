package identify

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/musicbrainz"
)

// Albums and movies that come on several discs. Every disc is a job of its
// own, in any order, and finds the others in the store.

var discSuffix = regexp.MustCompile(`(?i)^(.*?\S)[\s,:-]*[\s(\[](?:disc|disk|cd)\s*(\d{1,2})(?:\s*(?:/|of|von)\s*(\d{1,2}))?\s*(?:[:-][^)\]]*)?[)\]]?$`)

// splitDisc takes "The Wall (Disc 1 of 2)" apart. 0 = not mentioned.
func splitDisc(title string) (name string, disc, discs int) {
	m := discSuffix.FindStringSubmatch(strings.TrimSpace(title))
	if m == nil {
		return title, 0, 0
	}
	disc, _ = strconv.Atoi(m[2])
	discs, _ = strconv.Atoi(m[3])
	if disc == 0 || discs != 0 && discs < disc {
		return title, 0, 0
	}
	return strings.TrimRight(m[1], " ,:-(["), disc, discs
}

// LabelDisc returns the number in the label of a disc, like RUMO_CD2, or 0. The label
// has to have something in common with the name of the album: MP3_CD2 may be the second
// disc of a collection.
func LabelDisc(label, album string) int {
	name, disc, _ := splitDisc(strings.ReplaceAll(label, "_", " "))
	if disc == 0 {
		return 0
	}
	name, album = fold(name, true), " "+fold(album, true)
	for _, word := range append(strings.Fields(name), name) { // they are often cut off
		if (len(word) >= 4 || word == name) && strings.Contains(album, " "+word) {
			return disc
		}
	}
	return 0
}

// albums returns the other audio CDs that are identified, newest first.
func (x *Identifier) albums(j *job.Job) (out []*job.Job) {
	jobs, err := x.Store.List()
	if err != nil {
		log.Printf("job list: %v", err)
	}
	for _, o := range slices.Backward(jobs) {
		if o.ID != j.ID && o.Identity != nil && o.Identity.Album != nil {
			out = append(out, o)
		}
	}
	return out
}

// sameSet looks for a set that other discs were already filed under and that
// still lacks this one. All discs of a set have to end up in the same release,
// even if this disc alone would rather suggest another edition.
func (x *Identifier) sameSet(ctx context.Context, j *job.Job, found []musicbrainz.Release) (*musicbrainz.Release, error) {
	others := x.albums(j)
	tried := map[string]bool{}
	for _, o := range others {
		a := o.Identity.Album
		if a.ReleaseID == "" || a.Discs < 2 || tried[a.ReleaseID] || !slices.ContainsFunc(found, func(r musicbrainz.Release) bool {
			return r.ID == a.ReleaseID || r.Group.ID != "" && r.Group.ID == a.GroupID
		}) {
			continue
		}
		tried[a.ReleaseID] = true
		r, err := x.MB.Release(ctx, a.ReleaseID)
		if err != nil {
			return nil, err
		}
		m, diff := findMedium(r, j.TOC)
		if diff <= 3 && !slices.ContainsFunc(others, func(p *job.Job) bool {
			return p.Identity.Album.ReleaseID == r.ID && p.Identity.Album.Disc == m.Position
		}) {
			return r, nil
		}
	}
	return nil, nil
}

// chooseMedium finds out which disc of a release this is, or asks. The medium
// is nil if the release has only one disc, which doesn't fit.
func chooseMedium(j *job.Job, r *musicbrainz.Release) (*musicbrainz.Medium, *job.Question) {
	if i := slices.IndexFunc(r.Media, func(m musicbrainz.Medium) bool { return m.Position == j.Decision.Disc }); i >= 0 {
		return &r.Media[i], nil
	}
	m, diff := findMedium(r, j.TOC)
	candidates := 0
	for _, o := range r.Media {
		if o.TrackCount == len(j.TOC.Offsets) {
			candidates++
		}
	}
	if len(r.Media) < 2 || diff <= 3 || candidates == 1 {
		return m, nil
	}
	var choices []job.Choice
	for _, o := range r.Media {
		label := fmt.Sprintf("Disc %d: %d tracks", o.Position, o.TrackCount)
		if o.Title != "" {
			label += ", " + o.Title
		}
		choices = append(choices, job.Choice{Label: label, Decision: job.Decision{Type: "music", ReleaseID: r.ID, Disc: o.Position}})
	}
	return nil, ask(job.AskDisc, fmt.Sprintf("Which disc of %s - %s is this? None of them clearly fits its %d tracks.",
		r.Artist, r.Title, len(j.TOC.Offsets)), choices...)
}

// textDisc makes an album from text. If other discs of that name are already there,
// it asks which one this is, unless it has a number of its own: they may come in any
// order. It also asks if an album of MP3 files may be an audiobook.
func (x *Identifier) textDisc(j *job.Job, t *job.CDText, source string) (*job.Identity, *job.Question) {
	id := textAlbum(j, t, source)
	if x.unclear(j, id, t) {
		return nil, ask(job.AskRelease, fmt.Sprintf("Is %s music or an audiobook?", strings.Trim(id.Album.Artist+" - "+id.Title, " -")),
			job.Choice{Label: "Music", Decision: job.Decision{Audiobook: new(false)}},
			job.Choice{Label: "Audiobook", Decision: job.Decision{Audiobook: new(true)}})
	}
	author, by := splitReader(t.Artist)
	if by == "" {
		by = common(t.Composers, len(j.Files))
	}
	x.fileAsBook(j, id, soundsLikeBook(t), author, by)
	if j.Decision.Disc > 0 {
		return id, nil
	}
	used := map[int]bool{}
	for _, o := range x.albums(j) {
		if a := o.Identity.Album; a.ReleaseID == "" && AlbumName(a.Artist, o.Identity.Title) == AlbumName(id.Album.Artist, id.Title) {
			used[a.Disc] = true
		}
	}
	numbered := id.Album.Discs > 1
	if len(used) == 0 || numbered && !used[id.Album.Disc] {
		return id, nil
	}
	free := 1
	for used[free] {
		free++
	}
	there := slices.Min(slices.Collect(maps.Keys(used)))
	if numbered {
		there = id.Album.Disc
	}
	return nil, ask(job.AskDisc, fmt.Sprintf("There is already a disc %d of %s - %s. Which disc is this?", there, id.Album.Artist, id.Title),
		job.Choice{Label: fmt.Sprintf("Disc %d", free), Decision: job.Decision{Type: "music", Tracks: t, Disc: free}})
}

// common returns the value that all n tracks have, or "".
func common(m map[int]string, n int) string {
	first := ""
	for _, v := range m {
		if first == "" {
			first = v
		}
		if v != first || len(m) < n {
			return ""
		}
	}
	return first
}

// Missing returns the discs of an album that aren't there yet.
func Missing(jobs []*job.Job, id *job.Identity) (missing []int) {
	if id == nil || id.Album == nil || id.Album.ReleaseID == "" {
		return nil
	}
	for _, n := range id.Album.CDs {
		if !slices.ContainsFunc(jobs, func(o *job.Job) bool {
			return o.Identity != nil && o.Identity.Album != nil && o.Identity.Album.ReleaseID == id.Album.ReleaseID && o.Identity.Album.Disc == n
		}) {
			missing = append(missing, n)
		}
	}
	return missing
}

// Answers for job.Decision.Part, other than the number of the part.
const (
	partWhole = 0
	PartBonus = -1
)

// askPart asks if the longest title is much too short for the movie: then it
// is either one part of it, or the disc has bonus material only.
func (x *Identifier) askPart(j *job.Job, id *job.Identity) *job.Question {
	if j.Decision.Part != nil || id.Type != "movie" || id.Runtime == 0 {
		return nil
	}
	ratio := mainSeconds(j.Files) / 60 / float64(id.Runtime)
	if ratio < 0.35 || ratio >= 0.8 || id.Source == "TheDiscDB" && !hasMain(id) {
		return nil
	}
	jobs, err := x.Store.List()
	if err != nil {
		log.Printf("job list: %v", err)
	}
	next := 1
	for _, o := range jobs {
		i := o.Identity
		if o.ID == j.ID || i == nil || i.Type != "movie" || i.TMDBID != id.TMDBID || !hasMain(i) {
			continue
		}
		if i.Part == 0 && ratio < 0.6 {
			return nil // the whole movie is there, so this is the bonus disc
		}
		next = max(next, i.Part+1)
	}
	next = cmp.Or(id.Disc, next)
	choice := func(label string, part int) job.Choice {
		return job.Choice{Label: label, Decision: job.Decision{Part: &part}}
	}
	other := 1
	if next == 1 {
		other = 2
	}
	return ask(job.AskPart, fmt.Sprintf("%s (%d) runs for %d minutes, but the longest title on this disc only for %.0f. What is it?",
		id.Title, id.Year, id.Runtime, mainSeconds(j.Files)/60),
		choice(fmt.Sprintf("Part %d of the movie", next), next),
		choice(fmt.Sprintf("Part %d of the movie", other), other),
		choice("Bonus material", PartBonus),
		choice("The whole movie", partWhole))
}

func hasMain(id *job.Identity) bool {
	for _, item := range id.Items {
		if item.Role == job.RoleMain {
			return true
		}
	}
	return false
}

func applyPart(j *job.Job, id *job.Identity, part int) {
	id.Part = max(part, 0)
	if part == PartBonus {
		for t, item := range id.Items {
			item.Role = job.RoleExtra
			id.Items[t] = item
		}
	} else if !hasMain(id) {
		id.Items = assignMovie(j.Files, 0)
	}
}

// WithoutDisc removes the number of the disc from the title of an album.
func WithoutDisc(title string) string {
	name, _, _ := splitDisc(title)
	return name
}
