package discdb

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
)

const answer = `{"data":{"mediaItems":{"nodes":[{"title":"The Knick","year":2014,"type":"Series","externalids":{"tmdb":"7"},"releases":[{"discs":[
{"index":1,"titles":[{"duration":"0:50:00","size":100,"item":{"title":"A","type":"Episode","season":"1","episode":"1"}},{"duration":"0:51:00","size":101,"item":null}]},
{"index":2,"titles":[{"duration":"0:52:00","size":200,"item":{"title":"C","type":"Episode","season":"1","episode":"3-4"}},{"duration":"0:53:00","size":201,"item":{"title":"D","type":"Episode","season":"1","episode":"5"}},{"duration":"0:05:00","size":9,"item":{"title":"Making of","type":"Extra"}}]}]}]}]}}}`

func TestLookup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, answer) }))
	defer srv.Close()
	c := &Client{srv.URL}
	d, err := c.Lookup(context.Background(), []Title{{201, 3180, ""}, {200, 3120, ""}, {9, 300, ""}, {8, 200, ""}})
	if err != nil || d == nil || d.Number != 2 || !d.TV || d.TMDBID != 7 {
		t.Fatal(d, err)
	}
	want := map[int]Match{0: {"Episode", "D", 1, []int{5}}, 1: {"Episode", "C", 1, []int{3, 4}}, 2: {"Extra", "Making of", 0, nil}}
	if !reflect.DeepEqual(d.Matches, want) {
		t.Error(d.Matches)
	}
	if d, _ := c.Lookup(context.Background(), []Title{{777, 3180, ""}}); d != nil {
		t.Error("recognized a foreign disc", d)
	}
	m, err := c.Episodes(context.Background(), 7, 1, []Title{{1, 3001, ""}, {2, 9999, ""}})
	if err != nil || len(m) != 1 || m[0].Name != "A" {
		t.Error(m, err)
	}
}

func TestSameSize(t *testing.T) {
	pause = 0
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls == 1 {
			fmt.Fprint(w, `{"errors":[{"message":"The request exceeded the configured timeout"}]}`)
			return
		}
		fmt.Fprint(w, `{"data":{"mediaItems":{"nodes":[{"title":"Interstellar","type":"Movie","releases":[{"discs":[{"index":1,"titles":[
			{"duration":"2:49:03","size":5,"sourceFile":"00100.mpls","item":{"title":"Interstellar","type":"MainMovie"}},
			{"duration":"2:49:03","size":5,"sourceFile":"00101.mpls","item":null}]}]}]}]}}}`)
	}))
	defer srv.Close()
	d, err := (&Client{srv.URL}).Lookup(context.Background(), []Title{{5, 10143, "00101.mpls"}, {5, 10143, "00100.mpls"}})
	if err != nil || d == nil || len(d.Matches) != 1 || d.Matches[1].Type != "MainMovie" || !reflect.DeepEqual(d.Same, []int{1}) {
		t.Error(d, err)
	}
}

// TestLive asks the real service: DOENER_LIVE=1 go test ./internal/discdb
func TestLive(t *testing.T) {
	if os.Getenv("DOENER_LIVE") == "" {
		t.Skip("DOENER_LIVE is not set")
	}
	c := &Client{"https://thediscdb.com/graphql"}
	d, err := c.Lookup(context.Background(), []Title{{27385927680, 5612, ""}, {6993813504, 1762, ""}})
	if err != nil || d == nil || d.TMDBID != 257368 || d.Matches[0].Type != "MainMovie" || d.Matches[1].Name != "Deleted Scenes" {
		t.Error(d, err)
	}
	d, err = c.Lookup(context.Background(), []Title{{45646921728, 10143, "00101.mpls"}, {45646921728, 10143, "00100.mpls"}})
	if err != nil || d == nil || d.TMDBID != 157336 || len(d.Matches) != 1 || d.Matches[1].Type != "MainMovie" {
		t.Error(d, err)
	}
	m, err := c.Episodes(context.Background(), 157744, 1, []Title{{0, 1, ""}})
	if err != nil {
		t.Error(m, err)
	}
}
