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
	for _, s := range []*string{&p.TMDB.APIKey, &p.Fanart.APIKey, &p.Jellyfin.APIKey, &p.Jellyfin.URL, &p.GnuDB.Email} {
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
	for _, key := range []func() (string, error){c.TMDB.Key, c.Fanart.Key, c.AcoustID.Key, c.Jellyfin.Key} {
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
	if u, err := url.Parse(c.AI.URL); err == nil && u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1" {
		hide(strings.TrimRight(c.AI.URL, "/"), "http://ai")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "/" {
		hide(home, "~")
	}
	return pairs
}
