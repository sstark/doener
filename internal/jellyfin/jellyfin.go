// Package jellyfin tells a Jellyfin server that there is something new.
package jellyfin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/sstark/doener/internal/httpx"
)

type Client struct{ server *httpx.Server }

// New returns nil without a URL: not everybody has a server.
func New(address, key string) (*Client, error) {
	if address == "" {
		return nil, nil
	}
	if key == "" {
		return nil, errors.New("jellyfin.url is set, but there is no API key (jellyfin.api_key_file)")
	}
	return &Client{httpx.NewServer(address, fmt.Sprintf(`MediaBrowser Token="%s"`, url.QueryEscape(key)))}, nil
}

// Scan starts a scan of all libraries. It doesn't wait for the end.
func (c *Client) Scan(ctx context.Context) error {
	_, err := c.server.Do(ctx, http.MethodPost, "/Library/Refresh")
	return err
}

// Check finds out whether the server can be reached and accepts the key.
func (c *Client) Check(ctx context.Context) error {
	_, err := c.server.Do(ctx, http.MethodGet, "/System/Info")
	return err
}
