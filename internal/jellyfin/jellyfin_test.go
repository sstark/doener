package jellyfin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestScan(t *testing.T) {
	scans := 0
	mux := http.NewServeMux()
	handle := func(pattern string, f func()) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != `MediaBrowser Token="secret"` {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			f()
			w.WriteHeader(http.StatusNoContent)
		})
	}
	handle("POST /jf/Library/Refresh", func() { scans++ })
	handle("GET /jf/System/Info", func() {})
	mux.Handle("/old/", http.RedirectHandler("/jf/Library/Refresh", http.StatusMovedPermanently))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	for _, c := range []struct{ path, key, want string }{
		{"/jf/", "secret", ""},
		{"/jf", "wrong", "doesn't accept the API key"},
		{"/old", "secret", "redirects to /jf/Library/Refresh"},
		{"/other", "secret", "404"},
	} {
		j, err := New(srv.URL+c.path, c.key)
		if err != nil {
			t.Fatal(err)
		}
		for _, err := range []error{j.Scan(t.Context()), j.Check(t.Context())} {
			if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("%s: %v", c.path, err)
			}
			if err != nil && strings.Contains(err.Error(), c.key) {
				t.Errorf("the key is in the message: %v", err)
			}
		}
	}
	if scans != 1 {
		t.Error(scans, "scans")
	}
}

func TestNew(t *testing.T) {
	if c, err := New("", ""); c != nil || err != nil {
		t.Error(c, err)
	}
	if _, err := New("http://localhost", ""); err == nil {
		t.Error("accepted without a key")
	}
}
