// Package fanart gets artwork from fanart.tv.
package fanart

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sstark/doener/internal/httpx"
)

// projectKey identifies doener, not its user, and is not a secret.
// https://fanart.tv/get-an-api-key/
const projectKey = "37d680b7b1b7379abbf76cec6d47a0dd"

type Client struct {
	http     httpx.Client
	url      string
	key      string // personal, optional
	language string
}

// New returns nil without a URL: artwork is optional. The personal key only
// makes new pictures available sooner.
func New(url, key, language string) *Client {
	if url == "" {
		return nil
	}
	short, _, _ := strings.Cut(language, "-")
	return &Client{http: httpx.Client{HTTP: http.Client{Timeout: time.Minute}},
		url: strings.TrimRight(url, "/"), key: key, language: short}
}

type image struct {
	URL    string `json:"url"`
	Lang   string `json:"lang"`
	Likes  string `json:"likes"`
	Season string `json:"season"`
}

// best prefers the user's language, then English, then textless pictures, and
// among those the most liked one. For backgrounds, textless comes first.
func (c *Client) best(images []image, textless bool) string {
	rank := func(i image) int {
		order := []string{c.language, "en", "", "00"}
		if textless {
			order = []string{"", "00", c.language, "en"}
		}
		if n := slices.Index(order, i.Lang); n >= 0 {
			return n
		}
		return len(order)
	}
	if len(images) == 0 {
		return ""
	}
	return slices.MinFunc(images, func(a, b image) int {
		la, _ := strconv.Atoi(a.Likes)
		lb, _ := strconv.Atoi(b.Likes)
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(lb, la))
	}).URL
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	q := url.Values{"api_key": {projectKey}}
	if c.key != "" {
		q.Set("client_key", c.key)
	}
	err := c.http.JSON(ctx, c.url+path+"?"+q.Encode(), nil, out)
	if errors.Is(err, httpx.ErrNotFound) {
		return nil // no artwork
	}
	return err
}

// add keeps only what was found.
func add(m map[string]string, name, url string) {
	if url != "" {
		m[name] = url
	}
}

// Movie returns file names, as Jellyfin and Kodi expect them, and their URLs.
func (c *Client) Movie(ctx context.Context, tmdbID int) (map[string]string, error) {
	var r struct {
		Poster     []image `json:"movieposter"`
		Background []image `json:"moviebackground"`
		HDLogo     []image `json:"hdmovielogo"`
		Logo       []image `json:"movielogo"`
		Disc       []image `json:"moviedisc"`
	}
	err := c.get(ctx, fmt.Sprintf("/movies/%d", tmdbID), &r)
	m := map[string]string{}
	add(m, "poster.jpg", c.best(r.Poster, false))
	add(m, "backdrop.jpg", c.best(r.Background, true))
	add(m, "logo.png", cmp.Or(c.best(r.HDLogo, false), c.best(r.Logo, false)))
	add(m, "disc.png", c.best(r.Disc, false))
	return m, err
}

// Show returns the artwork for the directory of a show.
func (c *Client) Show(ctx context.Context, tvdbID, season int) (map[string]string, error) {
	var r struct {
		Poster     []image `json:"tvposter"`
		Background []image `json:"showbackground"`
		HDLogo     []image `json:"hdtvlogo"`
		Logo       []image `json:"clearlogo"`
		Season     []image `json:"seasonposter"`
	}
	err := c.get(ctx, fmt.Sprintf("/tv/%d", tvdbID), &r)
	r.Season = slices.DeleteFunc(r.Season, func(i image) bool { return i.Season != strconv.Itoa(season) })
	m := map[string]string{}
	add(m, "poster.jpg", c.best(r.Poster, false))
	add(m, "backdrop.jpg", c.best(r.Background, true))
	add(m, "logo.png", cmp.Or(c.best(r.HDLogo, false), c.best(r.Logo, false)))
	name := fmt.Sprintf("season%02d-poster.jpg", season)
	if season == 0 {
		name = "season-specials-poster.jpg"
	}
	add(m, name, c.best(r.Season, false))
	return m, err
}

// Artist returns the artwork for an artist, and the cover of one album.
func (c *Client) Artist(ctx context.Context, artistID, groupID string) (art map[string]string, cover string, err error) {
	var r struct {
		Thumb      []image `json:"artistthumb"`
		Background []image `json:"artistbackground"`
		HDLogo     []image `json:"hdmusiclogo"`
		Logo       []image `json:"musiclogo"`
		Albums     map[string]struct {
			Cover []image `json:"albumcover"`
		} `json:"albums"`
	}
	err = c.get(ctx, "/music/"+url.PathEscape(artistID), &r)
	art = map[string]string{}
	add(art, "folder.jpg", c.best(r.Thumb, true))
	add(art, "backdrop.jpg", c.best(r.Background, true))
	add(art, "logo.png", cmp.Or(c.best(r.HDLogo, true), c.best(r.Logo, true)))
	return art, c.best(r.Albums[groupID].Cover, true), err
}

// Download fetches one of the returned URLs.
func (c *Client) Download(ctx context.Context, url string) ([]byte, error) {
	return c.http.Get(ctx, url, nil)
}
