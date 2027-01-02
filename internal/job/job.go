// Package job holds the persistent state of every disc.
package job

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type State string

const (
	Ripping    State = "ripping"
	Ripped     State = "ripped"      // waiting to be identified
	NeedsInput State = "needs-input" // a question is open
	Ready      State = "ready"       // identified, waiting for encoding and tagging
	Prepared   State = "prepared"    // finished in the staging area, waiting to be published
	Done       State = "done"
	Parked     State = "parked" // the user chose to leave it alone
	Failed     State = "failed"
)

type Kind string

const (
	Video Kind = "video"
	Music Kind = "music"
)

type Job struct {
	ID          string    `json:"id"`
	Kind        Kind      `json:"kind"`
	State       State     `json:"state"`
	Created     time.Time `json:"created"`
	Updated     time.Time `json:"updated"`
	Drive       string    `json:"drive,omitempty"`
	Label       string    `json:"label"`               // volume label
	DiscName    string    `json:"disc_name,omitempty"` // nicer name found by MakeMKV
	DiscType    string    `json:"disc_type,omitempty"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	Dir         string    `json:"dir"`
	Files       []File    `json:"files,omitempty"`
	Artwork     []string  `json:"artwork,omitempty"` // pictures we added to the library
	TOC         *TOC      `json:"toc,omitempty"`
	CDText      *CDText   `json:"cd_text,omitempty"`

	// Extras of a movie or show: whether the user wants them, and the titles on the
	// disc that aren't here for that reason.
	Extras  bool  `json:"extras,omitempty"`
	LeftOut []int `json:"left_out,omitempty"`
	// Gone describes titles that could not be ripped. See Lost.
	Gone []File `json:"gone,omitempty"`
	// Partial is set if this is only what an earlier job was missing.
	Partial bool `json:"partial,omitempty"`
	// Refetch means that the missing titles should be ripped when the disc is back.
	Refetch bool `json:"refetch,omitempty"`

	Decision Decision  `json:"decision"`
	Identity *Identity `json:"identity,omitempty"`
	Publish  bool      `json:"publish,omitempty"` // the user said so, if that is needed
	Question *Question `json:"question,omitempty"`

	AskAll   bool      `json:"ask_all,omitempty"` // the user doesn't want automatic choices
	Started  bool      `json:"started,omitempty"` // encoding or tagging has begun
	Progress string    `json:"progress,omitempty"`
	Rip      *Rip      `json:"rip,omitempty"` // only while a video is being ripped
	Error    string    `json:"error,omitempty"`
	Warnings []string  `json:"warnings,omitempty"`
	Attempts int       `json:"attempts,omitempty"`
	RetryAt  time.Time `json:"retry_at,omitzero"`
	Log      []string  `json:"log,omitempty"`
}

// Rip is what was seen of a running rip.
type Rip struct {
	History []Sample  `json:"history,omitempty"` // about one per minute, the last is current
	Grown   time.Time `json:"grown,omitzero"`    // when something was saved last
	// The last time that nothing was saved for a while
	BreakFrom time.Time `json:"break_from,omitzero"`
	BreakTo   time.Time `json:"break_to,omitzero"`
	// The title that is being saved, if titles are saved one after the other
	File      string `json:"file,omitempty"`
	Title     int    `json:"title,omitempty"`
	Number    int    `json:"number,omitempty"` // it is the first, second...
	Of        int    `json:"of,omitempty"`
	FileBytes int64  `json:"file_bytes,omitempty"`
	FileTotal int64  `json:"file_total,omitempty"`
	FailedAt  int64  `json:"failed_at,omitempty"` // where an earlier attempt failed, in bytes

	Errors    int       `json:"errors,omitempty"` // read errors, also those that a second attempt solved
	LastError time.Time `json:"last_error,omitzero"`
	Where     string    `json:"where,omitempty"` // on the disc
}

// Sample is how much was saved at a time.
type Sample struct {
	At    time.Time `json:"at"`
	Bytes int64     `json:"bytes"`
}

// File is one ripped title or track.
type File struct {
	Name     string  `json:"name"` // relative to Job.Dir
	Title    int     `json:"title"`
	Seconds  float64 `json:"seconds"`
	Size     int64   `json:"size,omitempty"`
	Chapters int     `json:"chapters,omitempty"`
	// As reported by MakeMKV for the title on the disc.
	DiscBytes   int64    `json:"disc_bytes,omitempty"`
	DiscSeconds float64  `json:"disc_seconds,omitempty"`
	Audio       []Audio  `json:"audio,omitempty"`
	Subtitles   []string `json:"subtitles,omitempty"` // languages
	Source      string   `json:"source,omitempty"`    // playlist on the disc, e.g. 00800.mpls, or path of an MP3 file
	Segments    string   `json:"segments,omitempty"`  // of the video on a Blu-ray
	Trimmed     bool     `json:"trimmed,omitempty"`   // unwanted languages were removed
	Encoded     bool     `json:"encoded,omitempty"`   // encoded, or tagged for music
	// Dest is set before the file is moved and Moved afterwards, so that an
	// interrupted move can be continued.
	Dest  string `json:"dest,omitempty"`
	Moved bool   `json:"moved,omitempty"`
}

// Audio is an audio track, or the sum of several.
type Audio struct {
	Language string `json:"language,omitempty"` // short code, "" = undefined
	Bytes    int64  `json:"bytes,omitempty"`    // 0 = unknown
}

// AllLanguages as the only language means that none is removed.
const AllLanguages = "all"

// TOC is the table of contents of an audio CD, in absolute frames (LBA+150). For an
// album of MP3 files it is made up from their lengths and has no disc ID.
type TOC struct {
	First   int    `json:"first"`
	Last    int    `json:"last"`
	Leadout int    `json:"leadout"`
	Offsets []int  `json:"offsets"`
	DiscID  string `json:"disc_id"`
}

// CDText is what an audio CD says about itself, or what GnuDB or the tags of MP3 files say.
type CDText struct {
	Artist  string         `json:"artist,omitempty"`
	Title   string         `json:"title,omitempty"`
	Year    int            `json:"year,omitempty"`
	Titles  map[int]string `json:"titles,omitempty"`  // by track number
	Artists map[int]string `json:"artists,omitempty"` // if they differ
	Genre   string         `json:"genre,omitempty"`   // only GnuDB and MP3 files have it
	// Only MP3 files have them; of an audiobook it may be the reader.
	Composers map[int]string `json:"composers,omitempty"`
	// Which disc of a set this is, if the label of a disc with MP3 files says so.
	Disc int `json:"disc,omitempty"`
}

// Decision collects what the user (or a selected choice) has settled. The
// identification runs again after each answer and treats these as given.
type Decision struct {
	Type      string `json:"type,omitempty"` // movie, tv or music
	TMDBID    int    `json:"tmdb_id,omitempty"`
	ReleaseID string `json:"release_id,omitempty"`
	Query     string `json:"query,omitempty"`
	Title     string `json:"title,omitempty"` // manual entry, without database
	Artist    string `json:"artist,omitempty"`
	Year      int    `json:"year,omitempty"`
	Season    *int   `json:"season,omitempty"`
	// Title number -> episodes. Empty list = extra, [-1] = leave out.
	Episodes  map[int][]int `json:"episodes,omitempty"`
	Tracks    *CDText       `json:"tracks,omitempty"`    // for a manual album
	Disc      int           `json:"disc,omitempty"`      // of an album
	Part      *int          `json:"part,omitempty"`      // of a movie, 0 = whole, -1 = bonus disc
	Versions  []Version     `json:"versions,omitempty"`  // of a movie, to keep
	Languages []string      `json:"languages,omitempty"` // of the audio, to keep
	Park      bool          `json:"park,omitempty"`
	Audiobook *bool         `json:"audiobook,omitempty"` // or music, nil = find out
	Add       bool          `json:"add,omitempty"`       // file it although something similar is there
}

// Version is one cut of a movie.
type Version struct {
	Title int    `json:"title"`
	Name  string `json:"name,omitempty"` // e.g. Director's Cut
}

// LeaveOut marks a title that is not filed in the library.
const LeaveOut = -1

// Merge applies a further answer. A new work invalidates season and episodes.
func (d *Decision) Merge(n Decision) {
	if n.Type != "" || n.TMDBID != 0 || n.ReleaseID != "" || n.Query != "" || n.Title != "" {
		if n.Audiobook == nil { // is still true for another edition
			n.Audiobook = d.Audiobook
		}
		*d = n
		return
	}
	if n.Audiobook != nil {
		d.Audiobook = n.Audiobook
	}
	d.Park = n.Park
	d.Add = d.Add || n.Add
	if n.Part != nil {
		d.Part = n.Part
	}
	if n.Versions != nil {
		d.Versions = n.Versions
	}
	if n.Languages != nil {
		d.Languages = n.Languages
	}
	if n.Season != nil {
		d.Season, d.Episodes = n.Season, nil
	}
	if n.Episodes != nil {
		d.Episodes = n.Episodes
	}
}

// Identity is the final result of the identification.
type Identity struct {
	Type     string         `json:"type"`
	TMDBID   int            `json:"tmdb_id,omitempty"`
	Title    string         `json:"title"`
	Year     int            `json:"year,omitempty"`
	Season   int            `json:"season,omitempty"`
	Disc     int            `json:"disc,omitempty"`
	InSeason int            `json:"episodes_in_season,omitempty"` // how many there are, 0 = unknown
	Items    map[int]Item   `json:"items"`                        // by File.Title
	Absent   map[int][]int  `json:"absent,omitempty"`             // episodes of the titles that are missing
	Album    *AlbumIdentity `json:"album,omitempty"`
	Source   string         `json:"source"` // how we know

	Runtime   int      `json:"runtime,omitempty"` // official, in minutes
	Part      int      `json:"part,omitempty"`    // of a movie on several discs, 0 = whole
	Original  string   `json:"original_language,omitempty"`
	Languages []string `json:"languages,omitempty"` // audio to keep, empty = all
}

const (
	RoleMain    = "main"
	RoleVersion = "version"
	RoleEpisode = "episode"
	RoleExtra   = "extra"
	RoleSkip    = "skip" // stays in the staging area
	RoleDrop    = "drop" // a version the user doesn't want: deleted in the end
	RoleTrack   = "track"
)

type Item struct {
	Role     string `json:"role"`
	Title    string `json:"title,omitempty"`
	Artist   string `json:"artist,omitempty"`
	Episodes []int  `json:"episodes,omitempty"`
	MBID     string `json:"mbid,omitempty"`
	Version  string `json:"version,omitempty"` // name of the cut before the user chose
	Why      string `json:"why,omitempty"`     // it was dropped without asking
}

type AlbumIdentity struct {
	Artist    string `json:"artist"` // of an audiobook, the author
	Audiobook bool   `json:"audiobook,omitempty"`
	Reader    string `json:"reader,omitempty"`
	Date      string `json:"date,omitempty"`
	ReleaseID string `json:"release_id,omitempty"`
	GroupID   string `json:"group_id,omitempty"`
	ArtistID  string `json:"artist_id,omitempty"`
	Disc      int    `json:"disc"`
	Discs     int    `json:"discs"`
	// Discs is only the least there can be.
	AtLeast   bool   `json:"at_least,omitempty"`
	CDs       []int  `json:"cds,omitempty"` // which of the discs are CDs
	DiscTitle string `json:"disc_title,omitempty"`
	Tracks    int    `json:"tracks"`
}

const (
	AskWork      = "work"
	AskSeason    = "season"
	AskEpisodes  = "episodes"
	AskRelease   = "release"
	AskExists    = "exists"
	AskVersions  = "versions"
	AskPart      = "part"
	AskDisc      = "disc"
	AskLanguages = "languages"
)

type Question struct {
	Kind    string    `json:"kind"`
	Text    string    `json:"text"`
	Choices []Choice  `json:"choices,omitempty"`
	Asked   time.Time `json:"asked"`
}

type Choice struct {
	Label    string   `json:"label"`
	Image    string   `json:"image,omitempty"`     // URL of a poster or cover
	AltImage string   `json:"alt_image,omitempty"` // if there is no Image
	Decision Decision `json:"decision"`
}

// IsMP3 reports whether this is an album of MP3 files instead of an audio CD.
func (j *Job) IsMP3() bool { return j.Kind == Music && j.TOC != nil && j.TOC.DiscID == "" }

// Name is what we call the disc in messages.
func (j *Job) Name() string {
	switch {
	case j.Identity != nil && j.Identity.Type == "tv":
		return withDisc(j.SeasonName(), j.Identity.Disc)
	case j.Identity != nil && j.Identity.Album != nil:
		a := j.Identity.Album
		name := a.Artist + " - " + j.Identity.Title
		if a.Discs > 1 {
			name += fmt.Sprintf(", disc %d", a.Disc)
			if !a.AtLeast {
				name += fmt.Sprintf(" of %d", a.Discs)
			}
		}
		return name
	case j.Identity != nil && j.Identity.Part != 0:
		return fmt.Sprintf("%s (%d), part %d", j.Identity.Title, j.Identity.Year, j.Identity.Part)
	case j.Identity != nil && j.Identity.Year != 0:
		return fmt.Sprintf("%s (%d)", j.Identity.Title, j.Identity.Year)
	case j.Identity != nil:
		return j.Identity.Title
	case j.labelName() != "":
		return j.labelName()
	case j.DiscName != "":
		return j.DiscName
	case j.Label != "":
		return j.Label
	}
	return "unnamed disc"
}

// SeasonName is the same for all discs of a season, "" if this is no show.
func (j *Job) SeasonName() string {
	if j.Identity == nil || j.Identity.Type != "tv" {
		return ""
	}
	return seasonName(j.Identity.Title, j.Identity.Season)
}

// labelName is the name of a disc of a show that is not identified yet, in the
// same form as later. It is "" unless season and disc are known, because
// a season alone may be a misunderstanding: Ocean's 11.
func (j *Job) labelName() string {
	if j.Kind != Video {
		return ""
	}
	l, n := ParseLabel(j.Label), ParseLabel(j.DiscName)
	title, season, disc := cmp.Or(n.Title, l.Title), cmp.Or(l.Season, n.Season), cmp.Or(l.Disc, n.Disc)
	if title == "" || season == 0 || disc == 0 {
		return ""
	}
	return withDisc(seasonName(title, season), disc)
}

func seasonName(title string, season int) string {
	return fmt.Sprintf("%s, season %d", title, season)
}

func withDisc(name string, disc int) string {
	if disc == 0 {
		return name
	}
	return fmt.Sprintf("%s, disc %d", name, disc)
}

// Episodes tells which episodes are on the disc, such as "episodes 1–4 of 10",
// or "" if there are none.
func (i *Identity) Episodes() string {
	if i == nil || i.Type != "tv" {
		return ""
	}
	var nums []int
	for _, item := range i.Items {
		if item.Role == RoleEpisode {
			nums = append(nums, item.Episodes...)
		}
	}
	if len(nums) == 0 {
		return ""
	}
	slices.Sort(nums)
	nums = slices.Compact(nums)
	var ranges []string
	for k := 0; k < len(nums); {
		first := k
		for k++; k < len(nums) && nums[k] == nums[k-1]+1; k++ {
		}
		s := strconv.Itoa(nums[first])
		if k-first > 1 {
			s += "–" + strconv.Itoa(nums[k-1])
		}
		ranges = append(ranges, s)
	}
	text := "episode "
	if len(nums) > 1 {
		text = "episodes "
	}
	text += strings.Join(ranges, ", ")
	if nums[len(nums)-1] <= i.InSeason { // some shows are numbered across seasons
		text += fmt.Sprintf(" of %d", i.InSeason)
	}
	return text
}

var titleWarning = regexp.MustCompile(`^title (\d+)\b`)

var missingWarning = regexp.MustCompile(`^title (\d+) \(\d+ minutes\) is missing$`)

// Lost describes the titles that are still missing. They keep their place among
// the episodes. Jobs of older versions only know the length.
func (j *Job) Lost() (files []File) {
	for _, t := range j.Missing() {
		if i := slices.IndexFunc(j.Gone, func(f File) bool { return f.Title == t }); i >= 0 {
			files = append(files, j.Gone[i])
			continue
		}
		f := File{Title: t}
		for _, w := range j.Warnings {
			var title int
			var minutes float64
			if n, _ := fmt.Sscanf(w, "title %d (%f minutes) is missing", &title, &minutes); n == 2 && title == t {
				f.Seconds, f.DiscSeconds = minutes*60, minutes*60
			}
		}
		files = append(files, f)
	}
	return files
}

// MissingWarning is the warning about a title that could not be ripped.
func MissingWarning(title int, seconds float64) string {
	return fmt.Sprintf("title %d (%.0f minutes) is missing", title, seconds/60)
}

// Missing returns the titles that could not be ripped.
func (j *Job) Missing() (titles []int) {
	for _, w := range j.Warnings {
		if m := missingWarning.FindStringSubmatch(w); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				titles = append(titles, n)
			}
		}
	}
	return titles
}

// OpenWarnings leaves out those about versions that the user doesn't want.
func (j *Job) OpenWarnings() (out []string) {
	for _, w := range j.Warnings {
		if m := titleWarning.FindStringSubmatch(w); m != nil && j.Identity != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && j.Identity.Items[n].Role == RoleDrop {
				continue
			}
		}
		out = append(out, w)
	}
	return out
}

// Logf appends to the job's own history.
func (j *Job) Logf(format string, args ...any) {
	j.Log = append(j.Log, time.Now().Format("2006-01-02 15:04:05 ")+fmt.Sprintf(format, args...))
}
