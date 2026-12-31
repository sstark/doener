// Package discdb asks TheDiscDB (https://thediscdb.com), which knows for many
// Blu-rays and DVDs what each MakeMKV title is.
package discdb

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sstark/doener/internal/httpx"
	"github.com/sstark/doener/internal/record"
)

type Client struct{ URL string }

// Title is what we know, or want to know, about a title.
type Title struct {
	Bytes   int64
	Seconds float64
	Source  string // playlist, if known
}

// Match is a title as described in the database.
type Match struct {
	Type     string // MainMovie, Episode, DeletedScene, Extra, Trailer, ...
	Name     string
	Season   int
	Episodes []int
}

// Disc is a disc that was recognized.
type Disc struct {
	TV      bool
	TMDBID  int
	Title   string
	Year    int
	Number  int
	Matches map[int]Match // by index into the titles asked for
	// Same are the titles in Matches that also have the same playlist. Others
	// may only look alike.
	Same []int
}

const fields = `title year type externalids{tmdb} releases{discs{index titles{duration size sourceFile item{title type season episode}}}}`

type item struct {
	Title       string `json:"title"`
	Year        int    `json:"year"`
	Type        string `json:"type"`
	ExternalIDs struct {
		TMDB string `json:"tmdb"`
	} `json:"externalids"`
	Releases []struct {
		Discs []struct {
			Index  int        `json:"index"`
			Titles []rawTitle `json:"titles"`
		} `json:"discs"`
	} `json:"releases"`
}

type rawTitle struct {
	Duration string `json:"duration"`
	Size     int64  `json:"size"`
	Source   string `json:"sourceFile"`
	Item     *struct {
		Title   string `json:"title"`
		Type    string `json:"type"`
		Season  string `json:"season"`
		Episode string `json:"episode"`
	} `json:"item"`
}

func (r rawTitle) seconds() float64 {
	var s float64
	for part := range strings.SplitSeq(r.Duration, ":") {
		n, _ := strconv.Atoi(part)
		s = s*60 + float64(n)
	}
	return s
}

var number = regexp.MustCompile(`\d+`)

func (r rawTitle) match() Match {
	m := Match{Type: r.Item.Type, Name: r.Item.Title}
	m.Season, _ = strconv.Atoi(r.Item.Season)
	nums := number.FindAllString(r.Item.Episode, 2)
	for _, s := range nums {
		n, _ := strconv.Atoi(s)
		m.Episodes = append(m.Episodes, n)
	}
	if len(m.Episodes) == 2 { // "3-5"
		first, last := m.Episodes[0], m.Episodes[1]
		m.Episodes = nil
		for n := first; n <= last && n < first+10; n++ {
			m.Episodes = append(m.Episodes, n)
		}
	}
	return m
}

// pause before trying again; the database is sometimes too slow for its own
// time limit.
var pause = 5 * time.Second

func (c *Client) query(ctx context.Context, where string) (items []item, err error) {
	for try := range 3 {
		if try > 0 {
			if err := record.Sleep(ctx, pause<<try); err != nil { // 10, 20 seconds
				return nil, err
			}
		}
		if items, err = c.queryOnce(ctx, where); err == nil || ctx.Err() != nil {
			break
		}
	}
	return items, err
}

func (c *Client) queryOnce(ctx context.Context, where string) ([]item, error) {
	body, err := json.Marshal(map[string]string{"query": "{mediaItems(first:5,where:" + where + "){nodes{" + fields + "}}}"})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", httpx.UserAgent)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	var res struct {
		Data struct {
			MediaItems struct {
				Nodes []item `json:"nodes"`
			} `json:"mediaItems"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		return nil, fmt.Errorf("TheDiscDB: %s: %w", resp.Status, err)
	}
	if len(res.Errors) > 0 {
		return nil, fmt.Errorf("TheDiscDB: %s", res.Errors[0].Message)
	}
	return res.Data.MediaItems.Nodes, nil
}

// minSeconds leaves out menus and logos, which many discs share.
const minSeconds = 600

// find returns the entry for a title. Several can have the same size, because
// they play the same video with other tracks: then the playlist decides.
func find(raws []rawTitle, t Title) *rawTitle {
	var first *rawTitle
	for i := range raws {
		r := &raws[i]
		if r.Size != t.Bytes || math.Abs(r.seconds()-t.Seconds) > 2 {
			continue
		}
		if t.Source != "" && r.Source == t.Source {
			return r
		}
		if first == nil {
			first = r
		}
	}
	return first
}

// Lookup recognizes a disc by the exact sizes of its longer titles. It
// returns nil if the disc is unknown.
func (c *Client) Lookup(ctx context.Context, titles []Title) (*Disc, error) {
	var long []Title
	for _, t := range titles {
		if t.Bytes > 0 && t.Seconds >= minSeconds {
			long = append(long, t)
		}
	}
	if len(long) == 0 {
		return nil, nil
	}
	slices.SortFunc(long, func(a, b Title) int { return int(math.Copysign(1, float64(b.Bytes-a.Bytes))) })
	var sizes []string
	for _, t := range long[:min(3, len(long))] {
		sizes = append(sizes, strconv.FormatInt(t.Bytes, 10))
	}
	items, err := c.query(ctx, "{releases:{some:{discs:{some:{disc:{titles:{some:{size:{in:["+strings.Join(sizes, ",")+"]}}}}}}}}}")
	if err != nil {
		return nil, err
	}
	var best *Disc
	bestHits := 0
	for _, it := range items {
		for _, r := range it.Releases {
			for _, d := range r.Discs {
				hits := 0
				out := &Disc{TV: strings.EqualFold(it.Type, "Series"), Title: it.Title, Year: it.Year, Number: d.Index, Matches: map[int]Match{}}
				out.TMDBID, _ = strconv.Atoi(it.ExternalIDs.TMDB)
				for i, t := range titles {
					raw := find(d.Titles, t)
					if raw == nil {
						continue
					}
					if t.Seconds >= minSeconds {
						hits++
					}
					if raw.Item != nil {
						out.Matches[i] = raw.match()
						if t.Source != "" && raw.Source == t.Source {
							out.Same = append(out.Same, i)
						}
					}
				}
				if hits > bestHits && hits*2 >= len(long) {
					best, bestHits = out, hits
				}
			}
		}
	}
	return best, nil
}

// Episodes recognizes the episodes of a known show by their running time to
// the second, which other editions often share. Only unambiguous titles are
// returned, by index.
func (c *Client) Episodes(ctx context.Context, tmdbID, season int, titles []Title) (map[int]Match, error) {
	items, err := c.query(ctx, fmt.Sprintf(`{externalids:{tmdb:{eq:"%d"}},type:{eq:"Series"}}`, tmdbID))
	if err != nil {
		return nil, err
	}
	out := map[int]Match{}
	for i, t := range titles {
		if t.Seconds < minSeconds {
			continue
		}
		found := map[string]Match{}
		for _, it := range items {
			for _, r := range it.Releases {
				for _, d := range r.Discs {
					for _, raw := range d.Titles {
						if raw.Item == nil || !strings.EqualFold(raw.Item.Type, "Episode") || math.Abs(raw.seconds()-t.Seconds) > 1 {
							continue
						}
						if m := raw.match(); m.Season == season && len(m.Episodes) > 0 {
							found[fmt.Sprint(m.Episodes)] = m
						}
					}
				}
			}
		}
		if len(found) == 1 {
			for _, m := range found {
				out[i] = m
			}
		}
	}
	return out, nil
}
