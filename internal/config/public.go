package config

import (
	"encoding/json"
	"net/url"
	"os"
	"strings"

	"github.com/BurntSushi/toml"
)

// Public returns the settings as TOML, without what is nobody's business.
func (c *Config) Public() string {
	p := *c
	if key, err := c.TMDB.Key(); err == nil { // it may be in a file or in the environment
		p.TMDB.APIKey = key
	}
	for _, s := range []*string{&p.TMDB.APIKey, &p.Fanart.APIKey, &p.Jellyfin.APIKey, &p.Jellyfin.URL,
		&p.Audiobookshelf.APIKey, &p.Audiobookshelf.URL, &p.GnuDB.Email} {
		if *s != "" {
			*s = "<removed>"
		}
	}
	if len(p.NotifyCommand) > 0 { // often has a token in it
		p.NotifyCommand = []string{"<removed>"}
	}
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(p); err != nil {
		return "# " + err.Error() + "\n"
	}
	return b.String()
}

// Redactions returns pairs of what must not be in a report and its replacement.
func (c *Config) Redactions() (pairs []string) {
	hide := func(secret, replacement string) {
		if len(secret) < 4 { // would tear other text apart
			return
		}
		pairs = append(pairs, secret, replacement)
		quoted, _ := json.Marshal(secret)
		for _, s := range []string{url.QueryEscape(secret), strings.Trim(string(quoted), `"`)} {
			if s != secret {
				pairs = append(pairs, s, replacement)
			}
		}
	}
	for _, key := range []func() (string, error){c.TMDB.Key, c.Fanart.Key, c.AcoustID.Key, c.Jellyfin.Key, c.Audiobookshelf.Key} {
		if s, err := key(); err == nil {
			hide(s, "<removed>")
		}
	}
	if c.MakeMKV.KeyFile != "" {
		if s, err := ReadSecret(c.MakeMKV.KeyFile); err == nil {
			hide(s, "<removed>")
		}
	}
	hide(c.GnuDB.Email, "<removed>")
	hide(strings.TrimRight(c.Jellyfin.URL, "/"), "http://jellyfin")
	hide(strings.TrimRight(c.Audiobookshelf.URL, "/"), "http://audiobookshelf")
	if u, err := url.Parse(c.AI.URL); err == nil && u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1" {
		hide(strings.TrimRight(c.AI.URL, "/"), "http://ai")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "/" {
		hide(home, "~")
	}
	return pairs
}

// FromPublic reads what Public has written, perhaps by another version of doener. It
// is only for a replay: whatever would run a program, reach a private server or
// needs a file of that computer is removed.
func FromPublic(text string) (*Config, error) {
	var c Config
	if _, err := toml.Decode(Example, &c); err != nil {
		return nil, err
	}
	if _, err := toml.Decode(text, &c); err != nil {
		return nil, err
	}
	c.Record, c.DesktopNotifications, c.NotifyCommand = false, false, nil
	c.Jellyfin, c.Audiobookshelf, c.Fanart = Jellyfin{}, Audiobookshelf{}, Fanart{}
	c.TMDB.APIKeyFile, c.AcoustID.UserKeyFile, c.MakeMKV.KeyFile = "", "", ""
	if c.GnuDB.Email != "" {
		c.GnuDB.Email = "removed@example.org"
	}
	return &c, nil
}
