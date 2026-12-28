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
	"github.com/sstark/doener/internal/media"
)

// The episodes of a finished job are checked where they are, and stay as they are.
func TestCheckEpisodes(t *testing.T) {
	f := setup(t)
	f.e.Config.Identify.TrustDiscOrder = true
	f.disc("THE_KNICK_S1_D1", 30, 31)
	f.rip()
	j := f.work()
	f.want(j, job.Done)
	if checks, err := f.e.ID.CheckEpisodes(context.Background(), []*job.Job{j}, func(string) {}); media.HasOCR() != (err == nil) || err != nil && !strings.Contains(err.Error(), "[ai]") {
		t.Error(err)
	} else if err == nil && (checks[0][0].Result != identify.Unclear || !strings.Contains(strings.Join(checks[0][0].Why, " "), "no AI")) {
		t.Errorf("%+v", checks)
	}

	mux := http.NewServeMux()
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

	before, _ := json.Marshal(j)
	checks, err := f.e.ID.CheckEpisodes(context.Background(), []*job.Job{j}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	credits := []string{"credits (3 guest stars)"}
	if want := [][]identify.Check{{
		{Title: 0, Episodes: []int{1}, Result: identify.Contradicted, Looks: 2, Why: credits},
		{Title: 1, Episodes: []int{2}, Result: identify.Confirmed, Why: credits},
	}}; !reflect.DeepEqual(checks, want) {
		t.Errorf("%+v", checks)
	}
	if after, _ := json.Marshal(f.get(j.ID)); string(after) != string(before) {
		t.Errorf("the job was changed: %s", after)
	}
	if left, _ := os.ReadDir(f.e.Config.StagingDir); len(left) > 1 {
		t.Error("temporary files are left:", left)
	}
}
