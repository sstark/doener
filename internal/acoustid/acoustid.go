// Package acoustid recognizes recordings by their sound.
package acoustid

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sstark/doener/internal/httpx"
	"github.com/sstark/doener/internal/record"
)

// appKey identifies doener, not its user, and is not a secret.
// https://acoustid.org/my-applications
const appKey = "sDXw14aeFd"

type Client struct {
	URL     string
	UserKey string // required from 2027 on
	// Fingerprint listens to a file, nil = with fpcalc.
	Fingerprint func(ctx context.Context, path string) (Fingerprint, error)
}

// Fingerprint is what a track sounds like.
type Fingerprint struct {
	Duration    float64 `json:"duration"`
	Fingerprint string  `json:"fingerprint"`
}

func fpcalc(ctx context.Context, path string) (fp Fingerprint, err error) {
	out, err := exec.CommandContext(ctx, "fpcalc", "-json", path).Output()
	if err != nil {
		record.From(ctx).Add(record.Evidence, map[string]any{"file": filepath.Base(path), "sound": fp, "error": err.Error()})
		return fp, fmt.Errorf("fpcalc: %w", err)
	}
	if err := json.Unmarshal(out, &fp); err != nil {
		return fp, fmt.Errorf("fpcalc: %w", err)
	}
	record.From(ctx).Add(record.Evidence, map[string]any{"file": filepath.Base(path), "sound": fp})
	return fp, nil
}

// Lookup returns the MusicBrainz recordings that sound like the file.
func (c *Client) Lookup(ctx context.Context, path string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	listen := c.Fingerprint
	if listen == nil {
		listen = fpcalc
	}
	fp, err := listen(ctx, path)
	if err != nil {
		return nil, err
	}
	form := url.Values{"format": {"json"}, "meta": {"recordingids"},
		"duration": {strconv.Itoa(int(fp.Duration))}, "fingerprint": {fp.Fingerprint}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", httpx.UserAgent)
	req.Header.Set("Acoustid-App-Key", appKey)
	if c.UserKey != "" {
		req.Header.Set("Acoustid-User-Key", c.UserKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var res struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Results []struct {
			Score      float64 `json:"score"`
			Recordings []struct {
				ID string `json:"id"`
			} `json:"recordings"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, fmt.Errorf("AcoustID: %s: %w", resp.Status, err)
	}
	if res.Error.Message != "" {
		return nil, fmt.Errorf("AcoustID: %s", res.Error.Message)
	}
	var ids []string
	for _, r := range res.Results {
		if r.Score < 0.8 {
			continue
		}
		for _, rec := range r.Recordings {
			ids = append(ids, rec.ID)
		}
	}
	return ids[:min(len(ids), 3)], nil
}
