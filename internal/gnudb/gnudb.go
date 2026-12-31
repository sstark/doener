// Package gnudb queries GnuDB, the successor of freedb.
package gnudb

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sstark/doener/internal/httpx"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/version"
)

type Client struct {
	http  httpx.Client
	url   string
	email string
}

// New returns nil without an e-mail address, because GnuDB insists on one.
func New(url, email string) *Client {
	if !strings.Contains(email, "@") {
		return nil
	}
	return &Client{http: httpx.Client{HTTP: http.Client{Timeout: 30 * time.Second}, Interval: time.Second}, url: url, email: email}
}

// discID computes the classic CDDB ID.
func discID(t *job.TOC) string {
	sum := 0
	for _, o := range t.Offsets {
		for s := o / 75; s > 0; s /= 10 {
			sum += s % 10
		}
	}
	length := t.Leadout/75 - t.Offsets[0]/75
	return fmt.Sprintf("%02x%04x%02x", sum%255, length, len(t.Offsets))
}

func (c *Client) command(ctx context.Context, cmd string) ([]string, error) {
	user, host, _ := strings.Cut(c.email, "@")
	b, err := c.http.Get(ctx, c.url+"?"+url.Values{"cmd": {cmd}, "proto": {"6"},
		"hello": {user + " " + host + " doener " + version.Number()}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var lines []string
	for s := bufio.NewScanner(strings.NewReader(string(b))); s.Scan(); {
		if s.Text() == "." {
			break
		}
		lines = append(lines, s.Text())
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("GnuDB: empty answer")
	}
	return lines, nil
}

// Lookup returns the first match, or nil.
func (c *Client) Lookup(ctx context.Context, t *job.TOC) (*job.CDText, error) {
	q := fmt.Sprintf("cddb query %s %d", discID(t), len(t.Offsets))
	for _, o := range t.Offsets {
		q += fmt.Sprintf(" %d", o)
	}
	lines, err := c.command(ctx, fmt.Sprintf("%s %d", q, t.Leadout/75))
	if err != nil {
		return nil, err
	}
	hit := ""
	switch code, rest, _ := strings.Cut(lines[0], " "); code {
	case "200":
		hit = rest
	case "210", "211":
		if len(lines) > 1 {
			hit = lines[1]
		}
	case "202":
		return nil, nil
	default:
		return nil, fmt.Errorf("GnuDB: %s", lines[0])
	}
	f := strings.SplitN(hit, " ", 3)
	if len(f) < 3 {
		return nil, nil
	}
	if strings.HasPrefix(f[2], "500 ") { // errors come disguised as a match
		return nil, fmt.Errorf("GnuDB: %s", f[2])
	}
	lines, err = c.command(ctx, "cddb read "+f[0]+" "+f[1])
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(lines[0], "210") {
		return nil, fmt.Errorf("GnuDB: %s", lines[0])
	}
	return parse(lines[1:], t.First), nil
}

var trackTitle = regexp.MustCompile(`^TTITLE(\d+)$`)

func parse(lines []string, first int) *job.CDText {
	r := &job.CDText{Titles: map[int]string{}, Artists: map[int]string{}}
	disc := ""
	for _, l := range lines {
		k, v, ok := strings.Cut(l, "=")
		if !ok || strings.HasPrefix(l, "#") {
			continue
		}
		switch m := trackTitle.FindStringSubmatch(k); {
		case k == "DTITLE":
			disc += v // long values continue on the next line
		case k == "DYEAR":
			r.Year, _ = strconv.Atoi(v)
		case k == "DGENRE":
			r.Genre += v
		case m != nil:
			n, _ := strconv.Atoi(m[1])
			r.Titles[n+first] += v
		}
	}
	artist, title, ok := strings.Cut(disc, " / ")
	if !ok {
		title = artist
	}
	r.Artist, r.Title = strings.TrimSpace(artist), strings.TrimSpace(title)
	return r
}
