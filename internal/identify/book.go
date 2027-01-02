package identify

import (
	"regexp"
	"slices"
	"strings"

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/musicbrainz"
)

// Audiobooks and audio dramas are audio CDs like any other, and only filed
// elsewhere. Without a directory for them they are treated as music.

var (
	// Not "speech" or "spoken word": that is also poetry, comedy and so on.
	bookGenre = regexp.MustCompile(`(?i)h(?:ö|oe|o)r\s?-?(?:buch|b(?:ü|ue|u)cher|spiel)|audio\s?-?(?:book|drama|play|theat)|radio\s?-?(?:play|drama)`)
	bookWords = regexp.MustCompile(`(?i)h(?:ö|oe)r(?:buch|spiel)|\baudio\s?-?(?:book|drama)|\bunabridged\b|` +
		`gekürzte\s+(?:lesung|ausgabe|fassung|hörfassung)|autorisierte\s+(?:lesung|lesefassung|hörfassung)|` + readBy)
	reader = regexp.MustCompile(`(?i)[\s,;:(\[-]*(?:` + readBy + `)\s*`)
)

const readBy = `\b(?:read|narrated)\s+by\b|\b(?:gelesen|vorgelesen|erzählt)\s+von\b`

// isBook tells what MusicBrainz says about a release.
func isBook(r *musicbrainz.Release) bool {
	return slices.Contains(r.Group.Secondary, "Audiobook") || slices.Contains(r.Group.Secondary, "Audio drama")
}

// soundsLikeBook guesses from text, if MusicBrainz doesn't know the disc.
func soundsLikeBook(t *job.CDText) bool {
	return bookGenre.MatchString(t.Genre) || bookWords.MatchString(t.Title) || bookWords.MatchString(t.Artist)
}

// musicGenre has what is common in the tags of MP3 files. "Other", "Speech" or "Vocal"
// can be anything.
var musicGenre = regexp.MustCompile(`(?i)\b(?:rock|pop|jazz|blues|metal|punk|folk|country|classical|klassik|electronica?|elektronisch|techno|house|trance|ambient|` +
	`hip[ -]?hop|rap|r&b|soul|funk|reggae|ska|disco|dance|indie|alternative|grunge|gothic|industrial|new wave|soundtrack|opera|oper|` +
	`chanson|schlager|latin|world|weltmusik|instrumental|symphony|swing|gospel|musical|music|musik|drum (?:&|and) bass|dubstep|hardcore|easy listening|new age)\b`)

// unclear reports whether only the user can tell if this is an audiobook or music. That
// is only asked about MP3 files, where audiobooks are common and the genre is often missing.
func (x *Identifier) unclear(j *job.Job, id *job.Identity, t *job.CDText) bool {
	return j.IsMP3() && x.Config.Library.Audiobooks != "" && j.Decision.Audiobook == nil &&
		!soundsLikeBook(t) && !musicGenre.MatchString(t.Genre) && x.sibling(j, id) == nil
}

// splitReader takes "Jane Doe read by John Roe" apart.
func splitReader(artist string) (author, by string) {
	m := reader.FindStringIndex(artist)
	if m == nil || m[0] == 0 {
		return artist, ""
	}
	return artist[:m[0]], strings.TrimRight(artist[m[1]:], " )]")
}

// creditedAuthor returns everyone before "read by", otherwise the first name.
func creditedAuthor(c musicbrainz.Credits) (author, by string) {
	if author, by = splitReader(c.String()); by == "" && len(c) > 0 {
		author = c[0].Name
	}
	return author, by
}

// fileAsBook turns an album into an audiobook, if it is one. What the user says
// comes first, then where the other discs of the set are.
func (x *Identifier) fileAsBook(j *job.Job, id *job.Identity, book bool, author, by string) {
	if x.Config.Library.Audiobooks == "" {
		return
	}
	if d := j.Decision.Audiobook; d != nil {
		book = *d
	} else if o := x.sibling(j, id); o != nil {
		book = o.Audiobook
	}
	if !book {
		return
	}
	id.Album.Audiobook, id.Album.Artist, id.Album.Reader = true, author, by
	for t, item := range id.Items {
		item.Artist = author
		id.Items[t] = item
	}
}

// AlbumName is the same for all discs of a set, however they are spelled. The
// title may have the number of the disc in it.
func AlbumName(artist, title string) string {
	author, _ := splitReader(artist)
	title, _, _ = splitDisc(title)
	return fold(author, true) + "/" + fold(title, true)
}

// sibling returns another disc of the same set, or nil. Without MusicBrainz it
// is one with the same name.
func (x *Identifier) sibling(j *job.Job, id *job.Identity) *job.AlbumIdentity {
	for _, o := range x.albums(j) {
		if r := id.Album.ReleaseID; r != "" && r == o.Identity.Album.ReleaseID || r == "" && AlbumName(o.Identity.Album.Artist, o.Identity.Title) == AlbumName(id.Album.Artist, id.Title) {
			return o.Identity.Album
		}
	}
	return nil
}
