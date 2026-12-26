package tmdb

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSeasonPosters(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"id":7,"name":"The Knick","seasons":[{"season_number":1,"poster_path":"/one.jpg"},{"season_number":2,"poster_path":null}]}`)
	}))
	defer srv.Close()
	w, err := New(srv.URL, "k", "en-US").Get(context.Background(), true, 7)
	if err != nil {
		t.Fatal(err)
	}
	if w.Poster != "" || len(w.Seasons) != 2 || w.SeasonPosters[1] != "https://image.tmdb.org/t/p/w342/one.jpg" || w.SeasonPosters[2] != "" {
		t.Errorf("%+v", w)
	}
}
