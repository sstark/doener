// Package musicbrainz looks up audio CDs.
package musicbrainz

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/sstark/doener/internal/httpx"
	"github.com/sstark/doener/internal/job"
)

type Client struct {
	http     httpx.Client
	url      string
	coverURL string
}

func New(url, coverURL string) *Client {
	return &Client{
		// MusicBrainz allows one request per second.
		http: httpx.Client{HTTP: http.Client{Timeout: 30 * time.Second}, Interval: 1100 * time.Millisecond},
		url:  strings.TrimRight(url, "/"), coverURL: strings.TrimRight(coverURL, "/"),
	}
}

type Credits []struct {
	Name   string `json:"name"`
	Join   string `json:"joinphrase"`
	Artist struct {
		ID string `json:"id"`
	} `json:"artist"`
}

func (c Credits) String() string {
	var b strings.Builder
	for _, a := range c {
		b.WriteString(a.Name + a.Join)
	}
	return b.String()
}

type Release struct {
	ID             string  `json:"id"`
	Title          string  `json:"title"`
	Date           string  `json:"date"`
	Country        string  `json:"country"`
	Disambiguation string  `json:"disambiguation"`
	Artist         Credits `json:"artist-credit"`
	Group          struct {
		ID    string `json:"id"`
		First string `json:"first-release-date"`
		// e.g. Live, Audiobook, Audio drama
		Secondary []string `json:"secondary-types"`
	} `json:"release-group"`
	Media []Medium `json:"media"`
}

type Medium struct {
	Position   int    `json:"position"`
	Title      string `json:"title"`
	Format     string `json:"format"`
	TrackCount int    `json:"track-count"`
	Discs      []struct {
		ID string `json:"id"`
	} `json:"discs"`
	Tracks []Track `json:"tracks"`
	Pregap *Track  `json:"pregap"` // hidden before track 1, position 0
}

type Track struct {
	Position  int     `json:"position"`
	Title     string  `json:"title"`
	Length    int     `json:"length"` // ms
	Artist    Credits `json:"artist-credit"`
	Recording struct {
		ID string `json:"id"`
	} `json:"recording"`
}

// Lookup finds releases for a disc. exact is false if the disc ID is unknown
// and the releases merely have similar track lengths. There may be no disc ID at all.
func (c *Client) Lookup(ctx context.Context, t *job.TOC) (releases []Release, exact bool, err error) {
	toc := fmt.Sprintf("%d+%d+%d", t.First, len(t.Offsets), t.Leadout)
	for _, o := range t.Offsets {
		toc += fmt.Sprintf("+%d", o)
	}
	var res struct {
		ID       string    `json:"id"`
		Releases []Release `json:"releases"`
	}
	err = c.http.JSON(ctx, fmt.Sprintf("%s/discid/%s?fmt=json&cdstubs=no&inc=artist-credits+release-groups&toc=%s",
		c.url, url.PathEscape(cmp.Or(t.DiscID, "-")), toc), nil, &res)
	if errors.Is(err, httpx.ErrNotFound) {
		return nil, false, nil
	}
	return res.Releases, t.DiscID != "" && res.ID == t.DiscID, err
}

// Search looks for releases by free text that have a disc with that many tracks.
func (c *Client) Search(ctx context.Context, query string, tracks int) ([]Release, error) {
	search := func(q string) ([]Release, error) {
		var res struct {
			Releases []Release `json:"releases"`
		}
		err := c.http.JSON(ctx, c.url+"/release?"+url.Values{
			"fmt": {"json"}, "limit": {"10"}, "dismax": {"true"}, "query": {q}}.Encode(), nil, &res)
		return res.Releases, err
	}
	all, err := search(query)
	return withTracks(all, tracks), err
}

func withTracks(all []Release, tracks int) []Release {
	return slices.DeleteFunc(all, func(r Release) bool {
		return !slices.ContainsFunc(r.Media, func(m Medium) bool { return m.TrackCount == tracks })
	})
}

// WithRecording returns the releases that contain a recording and have a disc
// with that many tracks.
func (c *Client) WithRecording(ctx context.Context, recording string, tracks int) ([]Release, error) {
	var res struct {
		Releases []Release `json:"releases"`
	}
	err := c.http.JSON(ctx, fmt.Sprintf("%s/release?fmt=json&limit=100&inc=media+release-groups+artist-credits&recording=%s",
		c.url, url.QueryEscape(recording)), nil, &res)
	if errors.Is(err, httpx.ErrNotFound) {
		return nil, nil
	}
	return withTracks(res.Releases, tracks), err
}

// Release returns the full track list.
func (c *Client) Release(ctx context.Context, id string) (*Release, error) {
	var r Release
	err := c.http.JSON(ctx, fmt.Sprintf("%s/release/%s?fmt=json&inc=artist-credits+recordings+release-groups+discids",
		c.url, url.PathEscape(id)), nil, &r)
	return &r, err
}

// Thumbnails returns the URLs of small front covers: of the very release, and
// of the album in general. Either may not exist.
func (c *Client) Thumbnails(r Release) (release, album string) {
	if r.ID != "" {
		release = fmt.Sprintf("%s/release/%s/front-250", c.coverURL, url.PathEscape(r.ID))
	}
	if r.Group.ID != "" {
		album = fmt.Sprintf("%s/release-group/%s/front-250", c.coverURL, url.PathEscape(r.Group.ID))
	}
	return release, album
}

// Cover returns the front cover, or nil if there is none.
func (c *Client) Cover(ctx context.Context, id string) ([]byte, error) {
	b, err := c.http.Get(ctx, fmt.Sprintf("%s/release/%s/front-1200", c.coverURL, url.PathEscape(id)), nil)
	if errors.Is(err, httpx.ErrNotFound) {
		return nil, nil
	}
	return b, err
}
