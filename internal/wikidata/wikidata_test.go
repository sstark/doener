package wikidata

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestCuts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.FormValue("query"), `"120"`) {
			t.Error(r.FormValue("query"))
		}
		fmt.Fprint(w, `{"results":{"bindings":[{"minutes":{"value":"178"},"partLabel":{"value":"theatrical version"}},
			{"minutes":{"value":"228"},"partLabel":{"value":"Blu-ray Disc"}},{"minutes":{"value":"228"},"partLabel":{"value":"extended cut"}}]}}`)
	}))
	defer srv.Close()
	got, err := New(srv.URL).Cuts(context.Background(), 120)
	if err != nil || !reflect.DeepEqual(got, []Cut{{178, "theatrical version"}, {228, "extended cut"}}) {
		t.Error(got, err)
	}
}

// TestLive asks the real service: DOENER_LIVE=1 go test ./internal/wikidata
func TestLive(t *testing.T) {
	if os.Getenv("DOENER_LIVE") == "" {
		t.Skip("DOENER_LIVE is not set")
	}
	got, err := New("https://query.wikidata.org/sparql").Cuts(context.Background(), 841)
	if err != nil || len(got) < 2 {
		t.Error(got, err)
	}
}
