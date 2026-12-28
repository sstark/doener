package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/llm"
	"github.com/sstark/doener/internal/tmdb"
)

// The episodes of a finished job are checked where they are, and stay as they are.
func TestCheckEpisodes(t *testing.T) {
	f := setup(t)
	f.e.Config.Identify.TrustDiscOrder = true
	f.disc("THE_KNICK_S1_D1", 30, 31)
	f.rip()
	j := f.work()
	f.want(j, job.Done)
	if _, err := f.e.ID.CheckEpisodes(context.Background(), j, func(string) {}); err == nil || !strings.Contains(err.Error(), "[ai]") {
		t.Error(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/tv/7/season/1", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"episodes":[{"episode_number":1,"guest_stars":[{"name":"Anna One"},{"name":"Bert One"},{"name":"Carl One"}]},
			{"episode_number":2,"guest_stars":[{"name":"Anna Two"},{"name":"Bert Two"},{"name":"Carl Two"}]},
			{"episode_number":3,"crew":[{"name":"Dora Three","job":"Director"}],"guest_stars":[{"name":"Anna Three"}]}]}`)
	})
	mux.HandleFunc("/api/show", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "Two") || !strings.Contains(string(b), `"images"`) {
			t.Errorf("the AI must only see pictures: %.300s", b)
		}
		fmt.Fprint(w, `{"message":{"content":"ANNA TWO\nBERT TWO\nCARL TWO"}}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	f.e.ID.AI = &llm.Client{URL: srv.URL, Model: "m"}
	f.e.ID.TMDB = tmdb.New(srv.URL, "k", "de-DE")

	before, _ := json.Marshal(j)
	checks, err := f.e.ID.CheckEpisodes(context.Background(), j, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	credits := []string{"credits (3 guest stars)"}
	if want := []identify.Check{
		{Title: 0, Episodes: []int{1}, Result: identify.Contradicted, Looks: 2, Why: credits},
		{Title: 1, Episodes: []int{2}, Result: identify.Confirmed, Why: credits},
	}; !reflect.DeepEqual(checks, want) {
		t.Errorf("%+v", checks)
	}
	if after, _ := json.Marshal(f.get(j.ID)); string(after) != string(before) {
		t.Errorf("the job was changed: %s", after)
	}
	if left, _ := os.ReadDir(f.e.Config.StagingDir); len(left) > 1 {
		t.Error("temporary files are left:", left)
	}
}
