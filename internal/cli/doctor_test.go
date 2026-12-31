package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sstark/doener/internal/config"
)

func TestUnused(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("ACOUSTID_USER_KEY", "")
	t.Setenv("FANART_API_KEY", "")
	c, err := config.Load(filepath.Join(bin, "none.toml"), false)
	if err != nil {
		t.Fatal(err)
	}
	before, after := acoustIDKeyRequired.Add(-time.Second), acoustIDKeyRequired
	check := func(now time.Time, want ...string) {
		t.Helper()
		var got []string
		for _, s := range unused(c, now) {
			name, _, _ := strings.Cut(s, ":")
			got = append(got, name)
		}
		if strings.Join(got, ", ") != strings.Join(want, ", ") {
			t.Errorf("%q instead of %q", got, want)
		}
	}
	check(before, "AI", "personal fanart.tv key", "AcoustID key", "GnuDB", "Jellyfin", "tesseract", "notify-send")
	if err := checkAcoustIDKey(c, before); err != nil {
		t.Error(err)
	}
	// From then on it is a problem instead.
	check(after, "AI", "personal fanart.tv key", "GnuDB", "Jellyfin", "tesseract", "notify-send")
	if checkAcoustIDKey(c, after) == nil {
		t.Error("the AcoustID key isn't missed")
	}

	t.Setenv("ACOUSTID_USER_KEY", "x")
	t.Setenv("FANART_API_KEY", "x")
	c.AI.Enabled, c.GnuDB.Email, c.Jellyfin.URL = true, "a@example.com", "http://localhost:8096"
	if err := os.WriteFile(filepath.Join(bin, "notify-send"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	check(before, "tesseract")
	if err := os.WriteFile(filepath.Join(bin, "tesseract"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	check(before)
	if err := checkAcoustIDKey(c, after); err != nil {
		t.Error(err)
	}

	c.Library.Audiobooks = "/books"
	check(before, "Audiobookshelf")
	c.Audiobookshelf.URL = "http://localhost:13378"
	check(before)

	c.Encode.Enabled, c.Fanart.URL, c.AcoustID.URL, c.Identify.TheDiscDB, c.Identify.Wikidata = false, "", "", "", ""
	check(after, "encoding", "TheDiscDB", "Wikidata", "fanart.tv", "AcoustID")
}
