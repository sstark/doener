// Package wikidata asks Wikidata how long the different cuts of a movie are.
package wikidata

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/sstark/doener/internal/httpx"
)

type Client struct {
	http httpx.Client
	url  string
}

func New(url string) *Client {
	return &Client{http: httpx.Client{HTTP: http.Client{Timeout: 30 * time.Second}}, url: url}
}

// Cut is a version of a movie.
type Cut struct {
	Minutes float64
	Name    string // e.g. director's cut
}

// P4947 = TMDB movie ID, P2047 = duration, P518 = applies to part, Q7727 = minute
const query = `SELECT ?minutes ?partLabel WHERE {
?movie wdt:P4947 "%d"; p:P2047 ?s.
?s psv:P2047 [wikibase:quantityAmount ?minutes; wikibase:quantityUnit wd:Q7727]; pq:P518 ?part.
SERVICE wikibase:label { bd:serviceParam wikibase:language "en,mul". } }`

// The same property is also used for media and countries.
var isCut = regexp.MustCompile(`(?i)\b(cut|version|edition|redux)\b`)

// Cuts returns the versions with a known running time; often there are none.
func (c *Client) Cuts(ctx context.Context, tmdbID int) (cuts []Cut, err error) {
	var res struct {
		Results struct {
			Bindings []struct {
				Minutes struct{ Value string }
				Part    struct{ Value string } `json:"partLabel"`
			}
		}
	}
	q := url.Values{"query": {fmt.Sprintf(query, tmdbID)}}
	header := http.Header{"Accept": {"application/sparql-results+json"}}
	if err := c.http.JSON(ctx, c.url+"?"+q.Encode(), header, &res); err != nil {
		return nil, err
	}
	for _, b := range res.Results.Bindings {
		if m, err := strconv.ParseFloat(b.Minutes.Value, 64); err == nil && m > 0 && isCut.MatchString(b.Part.Value) {
			cuts = append(cuts, Cut{m, b.Part.Value})
		}
	}
	return cuts, nil
}
