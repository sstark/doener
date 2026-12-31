package record

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// All clients use the default transport, so that this is the only place that has
// to know about requests. It does nothing without a session in the context.
func init() { http.DefaultTransport = &transport{http.DefaultTransport} }

type transport struct{ next http.RoundTripper }

// CloseIdleConnections is what http.Client and httptest look for.
func (t *transport) CloseIdleConnections() {
	if c, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// Exchange is a request and its answer.
type Exchange struct {
	Method   string            `json:"method"`
	URL      string            `json:"url"`
	Body     string            `json:"body,omitempty"`
	BodyHash string            `json:"body_hash,omitempty"` // if Body is private
	Status   int               `json:"status,omitempty"`
	Header   map[string]string `json:"header,omitempty"`
	Response string            `json:"response,omitempty"`
	Bytes    int               `json:"bytes"` // of the response; pictures are not kept
	Seconds  float64           `json:"seconds"`
	Error    string            `json:"error,omitempty"`
	Private  *Private          `json:"private,omitempty"`
}

type Private struct {
	Body     string `json:"body,omitempty"`
	Response string `json:"response,omitempty"`
}

type privateKey struct{}

type privacy struct {
	body     []byte
	response bool
}

// WithPrivate marks a request with subtitles in it. body is recorded instead of the
// real one, which may be full of pictures. response tells if the answer has
// subtitles as well.
func WithPrivate(ctx context.Context, body []byte, response bool) context.Context {
	return context.WithValue(ctx, privateKey{}, privacy{body, response})
}

// SecretParams are query parameters with keys, or with the e-mail address (GnuDB).
var SecretParams = []string{"api_key", "client_key", "hello"}

func shownURL(u *url.URL) string {
	c := *u
	c.User = nil
	q := c.Query()
	changed := false
	for _, p := range SecretParams {
		if q.Has(p) {
			q.Set(p, "removed")
			changed = true
		}
	}
	if changed {
		c.RawQuery = q.Encode()
	}
	return c.String()
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	s, answers := From(req.Context()), answersOf(req.Context())
	if s == nil && answers == nil {
		return t.next.RoundTrip(req)
	}
	start := time.Now()
	x := Exchange{Method: req.Method, URL: shownURL(req.URL)}
	private, isPrivate := req.Context().Value(privateKey{}).(privacy)
	if isPrivate {
		x.BodyHash = fmt.Sprintf("%x", sha256.Sum256(private.body))
		x.Private = &Private{Body: string(private.body)}
	} else if req.GetBody != nil {
		if body, err := req.GetBody(); err == nil {
			b, _ := io.ReadAll(body)
			body.Close()
			x.Body = string(b)
		}
	}
	if answers != nil {
		if a, err := answers(x); a != nil || err != nil {
			if req.Body != nil {
				req.Body.Close()
			}
			if err != nil {
				return nil, err
			}
			return a.response(req)
		}
	}
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		x.Error, x.Seconds = err.Error(), time.Since(start).Seconds()
		s.Add(HTTP, x)
		return resp, err
	}
	x.Status = resp.StatusCode
	x.Header = map[string]string{}
	for _, h := range []string{"Content-Type", "Retry-After", "X-RateLimit-Zone"} {
		if v := resp.Header.Get(h); v != "" {
			x.Header[h] = v
		}
	}
	resp.Body = &tee{ReadCloser: resp.Body, picture: strings.HasPrefix(resp.Header.Get("Content-Type"), "image/"), done: func(b []byte, n int, err error) {
		x.Bytes, x.Seconds = n, time.Since(start).Seconds()
		if err != nil {
			x.Error = err.Error()
		}
		if isPrivate && private.response {
			x.Private.Response = string(b)
		} else {
			x.Response = string(b)
		}
		s.Add(HTTP, x)
	}}
	return resp, nil
}

// tee remembers what is read, until the body is closed.
type tee struct {
	io.ReadCloser
	picture bool
	seen    bytes.Buffer
	n       int
	err     error
	done    func(b []byte, n int, err error)
}

func (t *tee) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	t.n += n
	if !t.picture {
		t.seen.Write(p[:n])
	}
	if err != nil && err != io.EOF {
		t.err = err
	}
	return n, err
}

func (t *tee) Close() error {
	if t.done != nil {
		t.done(t.seen.Bytes(), t.n, t.err)
		t.done = nil
	}
	return t.ReadCloser.Close()
}
