// Package httpx is the small JSON client shared by the metadata services.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const userAgent = "doener/0.1 (disc archiver)"

// ErrNotFound is a 404 from the service.
var ErrNotFound = errors.New("not found")

type Client struct {
	HTTP     http.Client
	Interval time.Duration // minimum time between requests

	mu   sync.Mutex
	last time.Time
}

func (c *Client) wait(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d := time.Until(c.last.Add(c.Interval)); d > 0 {
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c.last = time.Now()
	return nil
}

// Get fetches a URL, retrying when the server is busy.
func (c *Client) Get(ctx context.Context, url string, header http.Header) ([]byte, error) {
	// Errors must not leak API keys that are part of the query.
	shown, _, _ := strings.Cut(url, "?")
	var last error
	for try := range 5 {
		if try > 0 {
			select {
			case <-time.After(time.Second << try): // 2, 4, 8, 16 seconds
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if err := c.wait(ctx); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, fmt.Errorf("bad URL %s", shown)
		}
		for k, v := range header {
			req.Header[k] = v
		}
		req.Header.Set("User-Agent", userAgent)
		resp, err := c.HTTP.Do(req)
		if err != nil {
			var inner interface{ Unwrap() error }
			if errors.As(err, &inner) {
				err = inner.Unwrap()
			}
			return nil, fmt.Errorf("%s: %w", shown, err)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusNotFound:
			return nil, fmt.Errorf("%s: %w", shown, ErrNotFound)
		case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
			last = fmt.Errorf("%s: %s", shown, resp.Status)
			continue
		case resp.StatusCode != http.StatusOK:
			return nil, fmt.Errorf("%s: %s", shown, resp.Status)
		case err != nil:
			return nil, fmt.Errorf("%s: %w", shown, err)
		}
		return body, nil
	}
	return nil, last
}

func (c *Client) JSON(ctx context.Context, url string, header http.Header, out any) error {
	b, err := c.Get(ctx, url, header)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, out); err != nil {
		shown, _, _ := strings.Cut(url, "?")
		return fmt.Errorf("%s: %w", shown, err)
	}
	return nil
}
