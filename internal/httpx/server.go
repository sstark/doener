package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Server is a media server of the user. Unlike Client it doesn't retry, and
// nothing is recorded.
type Server struct {
	url, authorization string
	http               http.Client
}

func NewServer(url, authorization string) *Server {
	return &Server{url: strings.TrimRight(url, "/"), authorization: authorization, http: http.Client{
		Timeout: 30 * time.Second,
		// Following would turn POST into GET. The user should enter the final URL.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Do sends a request without a body and returns the answer.
func (s *Server) Do(ctx context.Context, method, path string) ([]byte, error) {
	return s.send(ctx, method, path, nil)
}

// Post sends v as JSON and returns the answer.
//
// TODO: only needed for a workaround, so put send back into Do once this is fixed:
// https://github.com/audiobookshelf/audiobookshelf/issues/2127
func (s *Server) Post(ctx context.Context, path string, v any) ([]byte, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return s.send(ctx, http.MethodPost, path, body)
}

func (s *Server) send(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.url+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", s.authorization)
	req.Header.Set("User-Agent", UserAgent)
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("%s doesn't accept the API key: %s", s.url, resp.Status)
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, fmt.Errorf("%s redirects to %s", req.URL, resp.Header.Get("Location"))
	case resp.StatusCode >= 300:
		return nil, fmt.Errorf("%s: %s", req.URL, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 16<<20))
}
