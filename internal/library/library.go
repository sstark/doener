// Package library names files and moves them to their final place.
package library

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"text/template"
	"unicode"
	"unicode/utf8"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/job"
)

var special = strings.NewReplacer(": ", " - ", ":", "-", "/", "-", "\\", "-", "?", "", "*", "", "\"", "'", "<", "", ">", "", "|", "-")

// Clean makes a string safe as a file name, also on SMB shares.
func Clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, special.Replace(s))
	s = strings.Join(strings.Fields(s), " ")
	for len(s) > 180 {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	s = strings.TrimLeft(strings.TrimRight(s, ". "), ". ")
	if s == "" {
		return "Unknown"
	}
	return s
}

func render(tmpl string, data any) (string, error) {
	t, err := template.New("name").Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if err := t.Execute(&b, data); err != nil {
		return "", err
	}
	p := filepath.Clean(b.String())
	if !filepath.IsLocal(p) {
		return "", fmt.Errorf("name %q leaves the library", p)
	}
	return p, nil
}

type movieName struct {
	Title        string
	Year, TMDBID int
}

type episodeName struct {
	Show                 string
	Year, TMDBID, Season int
	SE, Title            string
}

type trackName struct {
	Artist, AlbumArtist, Album string
	Year, Disc, Discs, Track   int
	Title                      string
}

// optional cleans a value that may be empty.
func optional(s string) string {
	if s == "" {
		return ""
	}
	return Clean(s)
}

// Dest returns the wanted path of a file, relative to root and including the
// extension. An empty path means that the file is not filed.
func Dest(c config.Library, j *job.Job, f job.File) (root, rel string, err error) {
	id := j.Identity
	item := id.Items[f.Title]
	ext := filepath.Ext(f.Name)
	switch item.Role {
	case job.RoleTrack:
		a := id.Album
		root, name := c.Music, c.Track
		if a.Audiobook && c.Audiobooks != "" {
			root, name = c.Audiobooks, c.Audiobook
		}
		rel, err = render(name, trackName{Artist: Clean(item.Artist), AlbumArtist: Clean(a.Artist), Album: Clean(id.Title),
			Year: id.Year, Disc: a.Disc, Discs: a.Discs, Track: f.Title, Title: Clean(item.Title)})
		if !strings.EqualFold(ext, ".mp3") {
			ext = ".flac" // also if it isn't converted yet
		}
		return root, rel + ext, err
	case job.RoleMain, job.RoleVersion:
		rel, err = render(c.Movie, movieName{Clean(id.Title), id.Year, id.TMDBID})
		if item.Title != "" {
			rel += " - " + Clean(item.Title) // Jellyfin offers these as versions
		}
		if id.Part > 0 {
			rel += fmt.Sprintf(" - part%d", id.Part) // Jellyfin plays these in a row
		}
		return c.Movies, rel + ext, err
	case job.RoleEpisode:
		se := fmt.Sprintf("S%02dE%02d", id.Season, item.Episodes[0])
		if n := len(item.Episodes); n > 1 {
			se += fmt.Sprintf("-E%02d", item.Episodes[n-1])
		}
		rel, err = render(c.Episode, episodeName{Clean(id.Title), id.Year, id.TMDBID, id.Season, se, optional(item.Title)})
		return c.Shows, rel + ext, err
	case job.RoleExtra:
		if Unwanted(c, j, f) {
			return "", "", nil
		}
		root = c.Movies
		if id.Type == "tv" {
			root = c.Shows
			rel, err = render(c.Episode, episodeName{Clean(id.Title), id.Year, id.TMDBID, id.Season, "X", ""})
		} else {
			rel, err = render(c.Movie, movieName{Clean(id.Title), id.Year, id.TMDBID})
		}
		name := fmt.Sprintf("%s - title %02d%s", Clean(j.Label), f.Title, ext)
		if item.Title != "" {
			name = Clean(item.Title) + ext
		}
		return root, filepath.Join(filepath.Dir(rel), "extras", name), err
	}
	return "", "", nil
}

// Unwanted reports whether a file is an extra that the user doesn't care about.
func Unwanted(c config.Library, j *job.Job, f job.File) bool {
	if j.Extras || j.Identity.Items[f.Title].Role != job.RoleExtra {
		return false
	}
	wanted, content := c.MovieExtras, job.RoleMain
	if j.Identity.Type == "tv" {
		wanted, content = c.ShowExtras, job.RoleEpisode
	}
	if wanted {
		return false
	}
	for _, item := range j.Identity.Items {
		if item.Role == content {
			return true
		}
	}
	return false // a bonus disc, put in on purpose
}

// CheckRoot makes sure that a library directory is there.
func CheckRoot(root string) error {
	st, err := os.Stat(root)
	if err != nil {
		return fmt.Errorf("library directory is not available (not mounted?): %w", err)
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", root)
	}
	return nil
}

// Free returns path, or a variant " - Version N" if it is taken.
func Free(path string) string {
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	for n := 2; ; n++ {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return path
		}
		path = fmt.Sprintf("%s - Version %d%s", base, n, ext)
	}
}

// Move renames, or copies and deletes across file systems. The destination
// only appears once it is complete.
func Move(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	err := os.Rename(src, dst)
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	tmp := dst + ".partial"
	if err := copyFile(src, tmp); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	return os.Remove(src)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	if err := errors.Join(err, out.Sync(), out.Close()); err != nil {
		return err
	}
	if n != st.Size() {
		return fmt.Errorf("copied only %d of %d bytes of %s", n, st.Size(), src)
	}
	return nil
}
