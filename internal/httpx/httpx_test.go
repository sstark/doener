package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBusy(t *testing.T) {
	for _, c := range []struct {
		code              int
		zone, after, want string
	}{
		{503, "global", "1", "mb.org is overloaded, too many requests from all its users together: 503 Service Unavailable"},
		{503, "ip", "1", `mb.org refuses more requests from here for now (limit "ip"): 503 Service Unavailable`},
		{429, "", "90", "mb.org refuses more requests from here for now, asks to wait 1m30s: 429 Too Many Requests"},
		{502, "", "", "https://mb.org/x: 502 Bad Gateway"},
	} {
		w := httptest.NewRecorder()
		if c.zone != "" {
			w.Header().Set("X-RateLimit-Zone", c.zone)
		}
		w.Header().Set("Retry-After", c.after)
		w.WriteHeader(c.code)
		resp := w.Result()
		resp.Request = httptest.NewRequest(http.MethodGet, "https://mb.org/x?key=secret", nil)
		if got := busy("https://mb.org/x", resp).Error(); got != c.want {
			t.Errorf("got  %s\nwant %s", got, c.want)
		}
	}
}
