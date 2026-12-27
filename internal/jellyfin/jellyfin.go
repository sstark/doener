// Package jellyfin tells a Jellyfin server that there is something new.
package jellyfin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/sstark/doener/internal/httpx"
)

type Client struct {
	url, key string
	http     http.Client
}

// New returns nil without a URL: not everybody has a server.
func New(url, key string) (*Client, error) {
	if url == "" {
		return nil, nil
	}
	if key == "" {
		return nil, errors.New("jellyfin.url is set, but there is no API key (jellyfin.api_key_file)")
	}
	return &Client{url: strings.TrimRight(url, "/"), key: key, http: http.Client{
		Timeout: 30 * time.Second,
		// Following would turn POST into GET. The user should enter the final URL.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *Client) do(ctx context.Context, method, path string) error {
	req, err := http.NewRequestWithContext(ctx, method, c.url+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", fmt.Sprintf(`MediaBrowser Token="%s"`, url.QueryEscape(c.key)))
	req.Header.Set("User-Agent", httpx.UserAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("%s doesn't accept the API key: %s", c.url, resp.Status)
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return fmt.Errorf("%s redirects to %s", req.URL, resp.Header.Get("Location"))
	case resp.StatusCode >= 300:
		return fmt.Errorf("%s: %s", req.URL, resp.Status)
	}
	return nil
}

// Scan starts a scan of all libraries. It doesn't wait for the end.
func (c *Client) Scan(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/Library/Refresh")
}

// Check finds out whether the server can be reached and accepts the key.
func (c *Client) Check(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/System/Info")
}
