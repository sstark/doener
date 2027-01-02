package identify

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/sstark/doener/internal/cdda"
	"github.com/sstark/doener/internal/httpx"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/musicbrainz"
)

// music identifies an audio CD. In this order:
//
//  1. the MusicBrainz disc ID, exact to the sector
//  2. CD-Text on the disc, looked up in MusicBrainz for the full details
//  3. GnuDB, treated the same way
//  4. the sound of some tracks (AcoustID)
//  5. complete CD-Text as it is
//
// For MP3 files, the tags take the place of the CD-Text, and there are neither a disc
// ID nor GnuDB. If they don't name the album, the name of the directory may.
//
// Everything found on the way ends up as a choice if none of it is certain.
func (x *Identifier) music(ctx context.Context, j *job.Job) (*job.Identity, *job.Question, error) {
	d := j.Decision
	if d.Audiobook != nil && *d.Audiobook && x.Config.Library.Audiobooks == "" {
		return nil, ask(job.AskRelease, "There is no directory for audiobooks. Set audiobooks in [library] and answer \"audiobook\" again, or \"music\" to file it there."), nil
	}
	switch {
	case d.ReleaseID != "":
		id, q, err := x.album(ctx, j, d.ReleaseID, "your answer")
		if errors.Is(err, httpx.ErrNotFound) {
			return nil, ask(job.AskRelease, "MusicBrainz has no release "+d.ReleaseID+"."), nil
		}
		return id, q, err
	case d.Tracks != nil:
		id, q := x.textDisc(j, d.Tracks, "your answer")
		return id, q, nil
	case d.Title != "":
		t := job.CDText{}
		if j.IsMP3() && j.CDText != nil { // the names of the tracks are still right
			t = *j.CDText
		}
		t.Artist, t.Title, t.Year = d.Artist, d.Title, d.Year
		id, q := x.textDisc(j, &t, "your answer")
		return id, q, nil
	case d.Query != "":
		found, err := x.MB.Search(ctx, d.Query, len(j.TOC.Offsets))
		if err != nil {
			return nil, nil, err
		}
		if len(found) == 0 {
			return nil, ask(job.AskRelease, fmt.Sprintf("Which album is this? Nothing with %d tracks found for %q.", len(j.TOC.Offsets), d.Query)), nil
		}
		return nil, ask(job.AskRelease, "Which album is this?", x.releaseChoices(found)...), nil
	}

	accept := func(r musicbrainz.Release, source string) (*job.Identity, *job.Question, error) {
		return x.album(ctx, j, r.ID, source)
	}
	var found []musicbrainz.Release
	var exact bool
	if len(j.TOC.Offsets) <= 99 { // more don't fit on an audio CD
		var err error
		if found, exact, err = x.MB.Lookup(ctx, j.TOC); err != nil {
			return nil, nil, err
		}
	}
	if r, err := x.sameSet(ctx, j, found); err != nil {
		return nil, nil, err
	} else if r != nil {
		return accept(*r, "another disc of the set")
	}
	x.prefer(found)
	if exact && len(found) > 0 {
		if sameAlbum(found) {
			// Editions of one album share the track list, so any will do.
			return accept(found[0], "disc ID")
		}
		if fit := fitting(found, j.CDText); len(fit) > 0 && sameAlbum(fit) {
			return accept(fit[0], "disc ID and CD-Text")
		}
		return nil, ask(job.AskRelease, "Which album is this? Its disc ID belongs to several albums.", x.releaseChoices(found)...), nil
	}

	// From here on every hit has to have matching track lengths.
	candidates := found // similar lengths, according to MusicBrainz
	var texts []job.Choice
	byText := func(t *job.CDText, source string) (*musicbrainz.Release, error) {
		if t == nil || t.Title == "" {
			return nil, nil
		}
		plain := *t // MusicBrainz has no disc numbers in titles
		plain.Title, _, _ = splitDisc(t.Title)
		hits, err := x.MB.Search(ctx, t.Artist+" "+plain.Title, len(j.TOC.Offsets))
		if err != nil {
			return nil, err
		}
		x.prefer(hits)
		fit := fitting(append(slices.Clone(found), hits...), &plain)
		candidates = append(candidates, hits...)
		choice := job.Choice{Label: fmt.Sprintf("%s (just as %s says)", strings.Trim(t.Artist+" - "+t.Title, " -"), source),
			Decision: job.Decision{Type: "music", Tracks: t}}
		if x.unclear(j, textAlbum(j, t, source), t) {
			music, book := choice, choice
			music.Label += ", as music"
			book.Label += ", as an audiobook"
			music.Decision.Audiobook, book.Decision.Audiobook = new(false), new(true)
			texts = append(texts, music, book)
		} else {
			texts = append(texts, choice)
		}
		return x.confirmed(ctx, j, fit)
	}
	text, source := j.CDText, "CD-Text"
	if j.IsMP3() {
		text, source = fromFiles(j)
	}
	if r, err := byText(text, source); r != nil || err != nil {
		if err != nil {
			return nil, nil, err
		}
		return accept(*r, source)
	}
	genre := ""
	if x.GnuDB != nil && !j.IsMP3() {
		t, err := x.GnuDB.Lookup(ctx, j.TOC)
		if err != nil {
			log.Printf("%s: %v", j.ID, err)
		}
		if t != nil {
			genre = t.Genre
		}
		if r, err := byText(t, "GnuDB"); r != nil || err != nil {
			if err != nil {
				return nil, nil, err
			}
			return accept(*r, "GnuDB")
		}
	}
	if x.AcoustID != nil {
		hits, sure, err := x.listen(ctx, j)
		if err != nil {
			return nil, nil, err
		}
		if sure {
			r, err := x.confirmed(ctx, j, hits)
			if err != nil {
				return nil, nil, err
			}
			if r != nil {
				return accept(*r, "AcoustID")
			}
		}
		candidates = append(hits, candidates...)
	}
	if complete(j.CDText, j.Files) {
		t := *j.CDText
		t.Genre = cmp.Or(genre, t.Genre)
		id, q := x.textDisc(j, &t, source)
		return id, q, nil
	}

	var unique []musicbrainz.Release
	for _, c := range candidates {
		if !slices.ContainsFunc(unique, func(u musicbrainz.Release) bool { return u.ID == c.ID }) {
			unique = append(unique, c)
		}
	}
	question := fmt.Sprintf("Which album is this? MusicBrainz doesn't know this disc (%d tracks).", len(j.TOC.Offsets))
	if len(unique) > 0 {
		question = "Which album is this? The disc ID is unknown, but these may fit."
	}
	if j.IsMP3() {
		question = fmt.Sprintf("Which album is this? The tags of the %d MP3 files don't tell enough.", len(j.Files))
	}
	return nil, ask(job.AskRelease, question, append(texts, x.releaseChoices(unique)...)...), nil
}

// fromFiles returns what the tags of MP3 files say, and where the name of the album is
// from.
func fromFiles(j *job.Job) (*job.CDText, string) {
	if j.CDText == nil || j.CDText.Title != "" {
		return j.CDText, "the tags"
	}
	t := *j.CDText
	t.Title = j.DiscName
	if artist, title, ok := strings.Cut(j.DiscName, " - "); ok && strings.TrimSpace(title) != "" {
		t.Artist, t.Title = strings.TrimSpace(artist), strings.TrimSpace(title)
	}
	return &t, "the directory"
}

func sameAlbum(r []musicbrainz.Release) bool {
	return !slices.ContainsFunc(r, func(o musicbrainz.Release) bool { return o.Group.ID != r[0].Group.ID })
}

// prefer sorts by the user's countries, then by date.
func (x *Identifier) prefer(r []musicbrainz.Release) {
	rank := func(c string) int {
		if i := slices.Index(x.Config.MusicBrainz.Countries, c); i >= 0 {
			return i
		}
		return len(x.Config.MusicBrainz.Countries)
	}
	slices.SortStableFunc(r, func(a, b musicbrainz.Release) int {
		return cmp.Or(cmp.Compare(rank(a.Country), rank(b.Country)), cmp.Compare(cmp.Or(a.Date, "9999"), cmp.Or(b.Date, "9999")))
	})
}

// fitting returns the releases with the given artist and title.
func fitting(releases []musicbrainz.Release, t *job.CDText) []musicbrainz.Release {
	if t == nil || t.Title == "" {
		return nil
	}
	var out []musicbrainz.Release
	for _, r := range releases {
		if Similarity(r.Title, t.Title) >= 0.85 && (t.Artist == "" || Similarity(r.Artist.String(), t.Artist) >= 0.8) {
			out = append(out, r)
		}
	}
	return out
}

// confirmed returns the first of the releases whose tracks are as long as
// those on the disc.
func (x *Identifier) confirmed(ctx context.Context, j *job.Job, releases []musicbrainz.Release) (*musicbrainz.Release, error) {
	if r, err := x.sameSet(ctx, j, releases); r != nil || err != nil {
		return r, err
	}
	for _, r := range releases[:min(len(releases), 5)] {
		full, err := x.MB.Release(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		if _, diff := findMedium(full, j.TOC); diff <= 3 {
			return full, nil
		}
	}
	return nil, nil
}

// listen recognizes a few tracks by their sound and returns the releases that
// have most of them. sure means that they agree on one album.
func (x *Identifier) listen(ctx context.Context, j *job.Job) (releases []musicbrainz.Release, sure bool, err error) {
	const sample = 4
	count := map[string]int{}
	known := map[string]musicbrainz.Release{}
	files := numbered(j.Files)
	step := max(1, len(files)/sample)
	tracks := 0
	for i := 0; i < len(files) && tracks < sample; i += step {
		ids, err := x.AcoustID.Lookup(ctx, filepath.Join(j.Dir, files[i].Name))
		if err != nil {
			// Not worth waiting for: it may be the key.
			log.Printf("%s: %v", j.ID, err)
			return nil, false, ctx.Err()
		}
		tracks++
		seen := map[string]bool{}
		for _, id := range ids {
			found, err := x.MB.WithRecording(ctx, id, len(j.TOC.Offsets))
			if err != nil {
				return nil, false, err
			}
			for _, r := range found {
				if !seen[r.ID] {
					seen[r.ID] = true
					known[r.ID] = r
					count[r.ID]++
				}
			}
		}
	}
	best := 0
	for _, n := range count {
		best = max(best, n)
	}
	for id, r := range known {
		if count[id] == best {
			releases = append(releases, r)
		}
	}
	slices.SortFunc(releases, func(a, b musicbrainz.Release) int { return cmp.Compare(a.ID, b.ID) })
	x.prefer(releases)
	return releases, len(releases) > 0 && best*4 >= tracks*3 && sameAlbum(releases), nil
}

// numbered leaves out the hidden track before track 1.
func numbered(files []job.File) []job.File {
	return slices.DeleteFunc(slices.Clone(files), func(f job.File) bool { return f.Title == 0 })
}

// untitled names a track that nobody has a title for.
func untitled(track int) string {
	if track == 0 {
		return "Hidden Track"
	}
	return fmt.Sprintf("Track %d", track)
}

func complete(t *job.CDText, files []job.File) bool {
	return t != nil && t.Title != "" && t.Artist != "" &&
		!slices.ContainsFunc(numbered(files), func(f job.File) bool { return t.Titles[f.Title] == "" })
}

// textAlbum takes everything from CD-Text, GnuDB or the user.
func textAlbum(j *job.Job, t *job.CDText, source string) *job.Identity {
	title, disc, discs := splitDisc(t.Title)
	if disc == 0 {
		disc = t.Disc
	}
	atLeast := discs == 0 && disc > 0
	disc = cmp.Or(j.Decision.Disc, disc, 1)
	atLeast = atLeast || discs < disc && disc > 1
	if atLeast {
		discs = max(disc, 2)
	}
	id := &job.Identity{Type: "music", Title: title, Year: t.Year, Source: source, Items: map[int]job.Item{},
		Album: &job.AlbumIdentity{Artist: t.Artist, Disc: disc, Discs: max(discs, 1), AtLeast: atLeast, Tracks: len(numbered(j.Files))}}
	if t.Year > 0 {
		id.Album.Date = strconv.Itoa(t.Year)
	}
	for _, f := range j.Files {
		title := t.Titles[f.Title]
		if f.Title == 0 {
			title = "" // CD-Text has the name of the album there
		}
		id.Items[f.Title] = job.Item{Role: job.RoleTrack, Title: cmp.Or(title, untitled(f.Title)),
			Artist: cmp.Or(t.Artists[f.Title], t.Artist)}
	}
	return id
}

func (x *Identifier) releaseChoices(found []musicbrainz.Release) []job.Choice {
	var out []job.Choice
	for _, r := range found[:min(len(found), 12)] {
		label := fmt.Sprintf("%s - %s", r.Artist, r.Title)
		if r.Disambiguation != "" {
			label += " [" + r.Disambiguation + "]"
		}
		if isBook(&r) {
			label += " [audiobook]"
		}
		label += fmt.Sprintf(" (%s %s)", cmp.Or(r.Date, "????"), r.Country)
		cover, album := x.MB.Thumbnails(r)
		out = append(out, job.Choice{Label: label, Image: cover, AltImage: album, Decision: job.Decision{Type: "music", ReleaseID: r.ID}})
	}
	return out
}

func (x *Identifier) album(ctx context.Context, j *job.Job, releaseID, source string) (*job.Identity, *job.Question, error) {
	r, err := x.MB.Release(ctx, releaseID)
	if err != nil {
		return nil, nil, err
	}
	m, q := chooseMedium(j, r)
	if q != nil {
		return nil, q, nil
	}
	id := &job.Identity{Type: "music", Title: r.Title, Source: source, Items: map[int]job.Item{},
		Album: &job.AlbumIdentity{Artist: r.Artist.String(), Date: r.Date, ReleaseID: r.ID, GroupID: r.Group.ID,
			Disc: 1, Discs: max(1, len(r.Media)), Tracks: len(j.TOC.Offsets)}}
	if len(r.Artist) > 0 {
		id.Album.ArtistID = r.Artist[0].Artist.ID
	}
	if date := cmp.Or(r.Group.First, r.Date); len(date) >= 4 {
		id.Year, _ = strconv.Atoi(date[:4])
	}
	if m != nil {
		id.Album.Disc, id.Album.DiscTitle = m.Position, m.Title
	}
	for _, o := range r.Media { // a set may have a DVD as well
		if len(r.Media) > 1 && (o.Format == "" || strings.Contains(o.Format, "CD")) {
			id.Album.CDs = append(id.Album.CDs, o.Position)
		}
	}
	for _, f := range j.Files {
		item := job.Item{Role: job.RoleTrack, Title: untitled(f.Title), Artist: id.Album.Artist}
		if m != nil {
			tracks := m.Tracks
			if m.Pregap != nil {
				tracks = append(slices.Clone(tracks), *m.Pregap)
			}
			for _, t := range tracks {
				if t.Position == f.Title {
					item.Title, item.MBID = t.Title, t.Recording.ID
					item.Artist = cmp.Or(t.Artist.String(), item.Artist)
				}
			}
		}
		id.Items[f.Title] = item
	}
	author, by := creditedAuthor(r.Artist)
	x.fileAsBook(j, id, isBook(r), author, by)
	return id, nil, nil
}

// findMedium picks the disc of a release: by disc ID, else by track lengths.
// diff is the average difference per track in seconds.
func findMedium(r *musicbrainz.Release, t *job.TOC) (best *musicbrainz.Medium, diff float64) {
	diff = math.Inf(1)
	for i := range r.Media {
		m := &r.Media[i]
		for _, d := range m.Discs {
			if d.ID == t.DiscID {
				return m, 0
			}
		}
		if m.TrackCount != len(t.Offsets) {
			continue
		}
		sum := 0.0
		for _, tr := range m.Tracks {
			if tr.Position >= t.First && tr.Position <= t.Last {
				sum += math.Abs(float64(tr.Length)/1000 - cdda.Seconds(t, tr.Position))
			}
		}
		if d := sum / float64(len(t.Offsets)); d < diff {
			best, diff = m, d
		}
	}
	return best, diff
}
