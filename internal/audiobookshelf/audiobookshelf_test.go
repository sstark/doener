package audiobookshelf

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestScan(t *testing.T) {
	const two = `{"id":"a","name":"Books","mediaType":"book"},{"id":"p","name":"Podcasts","mediaType":"podcast"},{"id":"b","name":"Kids","mediaType":"book"}`
	for _, c := range []struct {
		name, key, user, libraries, broken string
		scans, scanErr, checkErr           string
	}{
		{name: "all", key: "secret", user: "root", libraries: two, scans: "a b"},
		{name: "admin", key: "secret", user: "admin", libraries: two, scans: "a b"},
		{name: "one fails", key: "secret", user: "root", libraries: two, broken: "a", scans: "b", scanErr: `library "Books"`},
		{name: "wrong key", key: "wrong", scanErr: "doesn't accept the API key", checkErr: "doesn't accept the API key"},
		{name: "no admin", key: "secret", user: "user", libraries: two, scanErr: "403", checkErr: "must belong to an admin"},
		{name: "only podcasts", key: "secret", user: "root", libraries: `{"id":"p","mediaType":"podcast"}`, scanErr: "no library", checkErr: "no library"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var scans []string
			mux := http.NewServeMux()
			handle := func(pattern string, f http.HandlerFunc) {
				mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("Authorization") != "Bearer secret" {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					f(w, r)
				})
			}
			handle("GET /abs/api/me", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintf(w, `{"type":%q}`, c.user) })
			handle("GET /abs/api/libraries", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintf(w, `{"libraries":[%s]}`, c.libraries) })
			handle("POST /abs/api/libraries/{id}/scan", func(w http.ResponseWriter, r *http.Request) {
				switch id := r.PathValue("id"); {
				case c.user == "user":
					w.WriteHeader(http.StatusForbidden)
				case id == c.broken:
					w.WriteHeader(http.StatusInternalServerError)
				default:
					scans = append(scans, id)
				}
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			a, err := New(srv.URL+"/abs/", c.key)
			if err != nil {
				t.Fatal(err)
			}
			check := func(err error, want string) {
				t.Helper()
				if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
					t.Errorf("%v instead of %q", err, want)
				}
			}
			check(a.Check(t.Context()), c.checkErr)
			if len(scans) > 0 {
				t.Error("the check started a scan")
			}
			check(a.Scan(t.Context()), c.scanErr)
			if got := strings.Join(scans, " "); got != c.scans {
				t.Errorf("scanned %q instead of %q", got, c.scans)
			}
		})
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
