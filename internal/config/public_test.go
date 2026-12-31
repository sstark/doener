package config

import (
	"strings"
	"testing"
)

func TestPublic(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	for _, k := range []string{"TMDB_API_KEY", "FANART_API_KEY", "ACOUSTID_USER_KEY", "JELLYFIN_API_KEY", "AUDIOBOOKSHELF_API_KEY"} {
		t.Setenv(k, "")
	}
	c, err := Load("/nonexistent", false)
	if err != nil {
		t.Fatal(err)
	}
	c.TMDB.APIKey, c.Fanart.APIKey, c.Jellyfin.APIKey = "tmdb-key", "fanart-key", "jelly-key"
	c.GnuDB.Email, c.Jellyfin.URL, c.NotifyCommand = "me@example.org", "http://nas:8096", []string{"push", "token"}
	c.Audiobookshelf.APIKey, c.Audiobookshelf.URL = "shelf-key", "http://books:13378"
	secrets := []string{"shelf-key", "books:13378", "tmdb-key", "fanart-key", "jelly-key", "me@example.org", "nas:8096", "/home/me"}
	text := strings.NewReplacer(c.Redactions()...).Replace(c.Public())
	for _, s := range append(secrets, "token") {
		if strings.Contains(text, s) {
			t.Errorf("%s is in\n%s", s, text)
		}
	}
	if !strings.Contains(text, "x265_10bit") || c.TMDB.APIKey != "tmdb-key" || c.NotifyCommand[1] != "token" {
		t.Error("too much was removed:", text)
	}
	all := strings.NewReplacer(c.Redactions()...).Replace(strings.Join(secrets, " ") + " me%40example.org")
	if strings.Contains(all, "key") || strings.Contains(all, "example") {
		t.Error(all)
	}
}
