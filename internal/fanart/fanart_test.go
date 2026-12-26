package fanart

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestKeys(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		w.Write([]byte("{}"))
	}))
	defer srv.Close()
	for key, want := range map[string]string{
		"":     "api_key=" + projectKey,
		"mine": "api_key=" + projectKey + "&client_key=mine",
	} {
		if _, err := New(srv.URL, key, "de").Movie(t.Context(), 1); err != nil || query != want {
			t.Error(query, err)
		}
	}
	if New("", "mine", "de") != nil {
		t.Error("not turned off")
	}
}
