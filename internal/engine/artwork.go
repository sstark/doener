package engine

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/library"
)

// MusicBrainz' special purpose artist, which has no meaningful pictures.
const variousArtists = "89ad4ac3-39f7-470e-963a-56509c546377"

const artworkDir = "artwork"

// artwork downloads pictures from fanart.tv to the staging area. Errors are
// only logged: pictures are nice to have.
func (e *Engine) artwork(ctx context.Context, j *job.Job) {
	id := j.Identity
	if e.Art == nil {
		return
	}
	var art map[string]string
	var err error
	switch {
	case id.Type == "movie" && id.TMDBID != 0:
		art, err = e.Art.Movie(ctx, id.TMDBID)
	case id.Type == "tv" && id.TMDBID != 0:
		var tvdb int
		if tvdb, err = e.ID.TMDB.TVDB(ctx, id.TMDBID); err == nil && tvdb != 0 {
			art, err = e.Art.Show(ctx, tvdb, id.Season)
		}
	case id.Album != nil && id.Album.Audiobook: // the cover is enough
	case id.Album != nil && id.Album.ArtistID != "" && id.Album.ArtistID != variousArtists:
		art, _, err = e.Art.Artist(ctx, id.Album.ArtistID, id.Album.GroupID)
	}
	if err != nil {
		log.Printf("%s: no artwork: %v", j.ID, err)
	}
	dir := filepath.Join(j.Dir, artworkDir)
	os.RemoveAll(dir) // of an earlier identification
	for name, url := range art {
		img, err := e.Art.Download(ctx, url)
		if err == nil {
			err = errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, name), img, 0o644))
		}
		if err != nil {
			log.Printf("%s: %s: %v", j.ID, name, err)
		}
	}
}

// publishArtwork moves the pictures next to the media in mediaDir, or to the
// directory of the show or artist. It only does so where all files are ours,
// and what is left is deleted from the staging area.
func (e *Engine) publishArtwork(j *job.Job, mediaDir string) {
	defer os.RemoveAll(filepath.Join(j.Dir, artworkDir))
	defer os.Remove(abs(j, "cover.jpg"))
	if mediaDir == "" {
		return
	}
	put := func(src, dir string) {
		dest := filepath.Join(dir, filepath.Base(src))
		if exists(dest) || !e.owned(dir) {
			return
		}
		// Recorded first, or the next picture would find a foreign file.
		e.update(j.ID, func(j *job.Job) { j.Artwork = append(j.Artwork, dest) })
		if err := library.Move(src, dest); err != nil {
			log.Printf("%s: %v", j.ID, err)
		}
	}
	if cover := abs(j, "cover.jpg"); exists(cover) {
		put(cover, mediaDir)
	}
	dir := mediaDir
	switch j.Identity.Type {
	case "tv":
		dir = topDir(e.Config.Library.Shows, mediaDir)
	case "music":
		if dir = topDir(e.Config.Library.Music, mediaDir); dir == mediaDir {
			return // the naming scheme has no directory per artist
		}
	}
	if dir == "" {
		return
	}
	pictures, _ := filepath.Glob(filepath.Join(j.Dir, artworkDir, "*"))
	for _, p := range pictures {
		put(p, dir)
	}
}

// owned reports whether a directory holds nothing but files from doener.
func (e *Engine) owned(dir string) bool {
	ours, err := e.ours()
	return err == nil && foreign(dir, ours) == ""
}

// topDir returns the first directory below root on the way to path, or "" if
// there is none.
func topDir(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return ""
	}
	first, _, _ := strings.Cut(rel, string(filepath.Separator))
	return filepath.Join(root, first)
}

// removeArtwork deletes our pictures from directories that hold nothing else
// any more, and then the empty directories themselves.
func removeArtwork(c config.Library, pictures []string) {
	for _, p := range pictures {
		dir := filepath.Dir(p)
		inUse := false
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() && !slices.Contains(pictures, path) {
				inUse = true
				return fs.SkipAll
			}
			return nil
		})
		if !inUse {
			os.Remove(p)
		}
	}
	for _, p := range pictures {
		removeEmpty(c, filepath.Dir(p))
	}
}
