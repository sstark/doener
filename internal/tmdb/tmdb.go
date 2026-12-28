// Package tmdb is a minimal client for The Movie Database.
package tmdb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sstark/doener/internal/httpx"
)

// ErrNoKey means that TMDB is not configured.
var ErrNoKey = errors.New("no TMDB API key configured")

type Client struct {
	http     httpx.Client
	url      string
	key      string
	language string
}

func New(url, key, language string) *Client {
	return &Client{
		http: httpx.Client{HTTP: http.Client{Timeout: 30 * time.Second}},
		url:  strings.TrimRight(url, "/"), key: key, language: language,
	}
}

// Work is a movie or a show.
type Work struct {
	ID       int
	TV       bool
	Title    string
	Original string
	Year     int
	Overview string
	Runtime  int    // minutes, movies only, 0 = unknown
	Seasons  []int  // shows only, and not in search results
	Poster   string // URL
	Language string // original language, short code

	SeasonPosters map[int]string // URLs, by season
}

type Episode struct {
	Number   int    `json:"episode_number"`
	Name     string `json:"name"`
	Overview string `json:"overview"`
	Runtime  int    `json:"runtime"`

	Crew   []Person `json:"crew"`
	Guests []Person `json:"guest_stars"`
}

// Person is somebody in the credits of an episode.
type Person struct {
	Name string `json:"name"`
	Job  string `json:"job"` // crew only, e.g. Director
}

type raw struct {
	ID            int    `json:"id"`
	Title         string `json:"title"`
	Name          string `json:"name"`
	OriginalTitle string `json:"original_title"`
	OriginalName  string `json:"original_name"`
	ReleaseDate   string `json:"release_date"`
	FirstAirDate  string `json:"first_air_date"`
	Overview      string `json:"overview"`
	Runtime       int    `json:"runtime"`
	Language      string `json:"original_language"`
	PosterPath    string `json:"poster_path"`
	Seasons       []struct {
		Number     int    `json:"season_number"`
		PosterPath string `json:"poster_path"`
	} `json:"seasons"`
}

func poster(path string) string {
	if path == "" {
		return ""
	}
	return "https://image.tmdb.org/t/p/w342" + path
}

func (r raw) work(tv bool) Work {
	w := Work{ID: r.ID, TV: tv, Title: r.Title, Original: r.OriginalTitle, Overview: r.Overview,
		Runtime: r.Runtime, Language: r.Language, Poster: poster(r.PosterPath), SeasonPosters: map[int]string{}}
	date := r.ReleaseDate
	if tv {
		w.Title, w.Original, date = r.Name, r.OriginalName, r.FirstAirDate
	}
	if len(date) >= 4 {
		w.Year, _ = strconv.Atoi(date[:4])
	}
	for _, s := range r.Seasons {
		w.Seasons = append(w.Seasons, s.Number)
		w.SeasonPosters[s.Number] = poster(s.PosterPath)
	}
	return w
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	if c.key == "" {
		return ErrNoKey
	}
	if q == nil {
		q = url.Values{}
	}
	if !q.Has("language") {
		q.Set("language", c.language)
	}
	h := http.Header{}
	if strings.HasPrefix(c.key, "eyJ") { // v4 token
		h.Set("Authorization", "Bearer "+c.key)
	} else {
		q.Set("api_key", c.key)
	}
	return c.http.JSON(ctx, c.url+path+"?"+q.Encode(), h, out)
}

func path(tv bool) string {
	if tv {
		return "tv"
	}
	return "movie"
}

// Search returns the matches in TMDB's own order.
func (c *Client) Search(ctx context.Context, tv bool, query string) ([]Work, error) {
	var res struct {
		Results []raw `json:"results"`
	}
	if err := c.get(ctx, "/search/"+path(tv), url.Values{"query": {query}}, &res); err != nil {
		return nil, err
	}
	var out []Work
	for _, r := range res.Results {
		out = append(out, r.work(tv))
	}
	return out, nil
}

// Get returns the details of one movie or show.
func (c *Client) Get(ctx context.Context, tv bool, id int) (Work, error) {
	var r raw
	err := c.get(ctx, fmt.Sprintf("/%s/%d", path(tv), id), nil, &r)
	return r.work(tv), err
}

// TVDB returns the ID of a show at TheTVDB, or 0.
func (c *Client) TVDB(ctx context.Context, show int) (int, error) {
	var res struct {
		ID int `json:"tvdb_id"`
	}
	err := c.get(ctx, fmt.Sprintf("/tv/%d/external_ids", show), nil, &res)
	return res.ID, err
}

// Season returns the episodes in the configured language.
func (c *Client) Season(ctx context.Context, show, season int) ([]Episode, error) {
	return c.SeasonIn(ctx, show, season, c.language)
}

func (c *Client) SeasonIn(ctx context.Context, show, season int, language string) ([]Episode, error) {
	var res struct {
		Episodes []Episode `json:"episodes"`
	}
	err := c.get(ctx, fmt.Sprintf("/tv/%d/season/%d", show, season), url.Values{"language": {language}}, &res)
	return res.Episodes, err
}
