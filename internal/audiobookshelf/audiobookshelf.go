// Package audiobookshelf tells an Audiobookshelf server that there is something new.
package audiobookshelf

import (
	"context"
	"encoding/json"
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
		return nil, errors.New("audiobookshelf.url is set, but there is no API key (audiobookshelf.api_key_file)")
	}
	return &Client{httpx.NewServer(address, "Bearer "+key)}, nil
}

func (c *Client) get(ctx context.Context, path string, v any) error {
	b, err := c.server.Do(ctx, http.MethodGet, path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("unexpected answer to %s: %w", path, err)
	}
	return nil
}

type library struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"` // book or podcast
}

// books returns the libraries for books. There is always at least one.
func (c *Client) books(ctx context.Context) (books []library, err error) {
	var all struct {
		Libraries []library `json:"libraries"`
	}
	if err := c.get(ctx, "/api/libraries", &all); err != nil {
		return nil, err
	}
	for _, l := range all.Libraries {
		if l.MediaType == "book" {
			books = append(books, l)
		}
	}
	if len(books) == 0 {
		return nil, errors.New("there is no library for books that the API key has access to")
	}
	return books, nil
}

// Scan starts a scan of all libraries for books. It doesn't wait for the end.
func (c *Client) Scan(ctx context.Context) error {
	books, err := c.books(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, l := range books {
		if _, err := c.server.Do(ctx, http.MethodPost, "/api/libraries/"+url.PathEscape(l.ID)+"/scan"); err != nil {
			errs = append(errs, fmt.Errorf("library %q: %w", l.Name, err))
		}
	}
	return errors.Join(errs...)
}

// Check finds out whether Scan would work, without starting one.
func (c *Client) Check(ctx context.Context) error {
	var user struct {
		Type string `json:"type"`
	}
	if err := c.get(ctx, "/api/me", &user); err != nil {
		return err
	}
	if user.Type != "root" && user.Type != "admin" {
		return errors.New("the API key must belong to an admin, others can't start a scan")
	}
	_, err := c.books(ctx)
	return err
}
