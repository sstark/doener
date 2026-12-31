// Package httpx is the small JSON client shared by the metadata services.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sstark/doener/internal/record"
	"github.com/sstark/doener/internal/version"
)

// UserAgent tells the services whom to contact, as MusicBrainz and Wikimedia
// demand.
var UserAgent = "doener/" + version.Number() + " (https://github.com/sstark/doener)"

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
		if err := record.Sleep(ctx, d); err != nil {
			return err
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
			// 2, 4, 8, 16 seconds and a bit. MusicBrainz' limit starts anew with
			// every second and is used up before its end, so after whole
			// seconds each attempt would meet the same exhausted part.
			if err := record.Sleep(ctx, time.Second<<try+350*time.Millisecond); err != nil {
				return nil, err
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
		req.Header.Set("User-Agent", UserAgent)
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
			last = busy(shown, resp)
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

// busy explains a 429 or 5xx. MusicBrainz answers 503 for all its limits and
// tells them apart by X-RateLimit-Zone, which is "global" if the limit for all
// users together is reached. Limit, Remaining and Reset are only in successful
// answers. Retry-After is always a second there, so only long times are shown.
func busy(shown string, resp *http.Response) error {
	host := resp.Request.URL.Host
	var text string
	switch zone := resp.Header.Get("X-RateLimit-Zone"); {
	case zone == "global":
		text = host + " is overloaded, too many requests from all its users together"
	case zone != "":
		text = fmt.Sprintf("%s refuses more requests from here for now (limit %q)", host, zone)
	case resp.StatusCode == http.StatusTooManyRequests:
		text = host + " refuses more requests from here for now"
	default:
		text = shown
	}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 60 {
		text += fmt.Sprintf(", asks to wait %v", time.Duration(s)*time.Second)
	}
	return fmt.Errorf("%s: %s", text, resp.Status)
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
