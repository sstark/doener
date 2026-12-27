package main

import (
	"errors"
	"os/exec"
	"time"

	"github.com/sstark/doener/internal/config"
)

// acoustIDKeyRequired is when AcoustID starts to refuse lookups without a user key:
// https://blog.acoustid.org/posts/2026-11-19-user-api-keys-required-for-lookups/
var acoustIDKeyRequired = time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)

const acoustIDKeyHint = "get one at https://acoustid.org/api-key and set acoustid.user_key_file"

// checkAcoustIDKey returns an error if CDs can't be recognized by their sound
// because of the key.
func checkAcoustIDKey(c *config.Config, now time.Time) error {
	key, err := c.AcoustID.Key()
	if err == nil && key == "" && !now.Before(acoustIDKeyRequired) {
		return errors.New("missing, so CDs can't be recognized by their sound; " + acoustIDKeyHint)
	}
	return err
}

// unused lists the features that are turned off or lack something, and what
// they would be good for. Mere preferences aren't mentioned.
func unused(c *config.Config, now time.Time) (out []string) {
	add := func(off bool, text string) {
		if off {
			out = append(out, text)
		}
	}
	add(!c.Encode.Enabled, "encoding: off, so videos keep their full size (encode.enabled)")
	add(!c.AI.Enabled, "AI: off; it can recognize episodes instead of asking you (ai.enabled)")
	add(c.Identify.TheDiscDB == "", "TheDiscDB: off; it knows the titles of many discs (identify.thediscdb_url)")
	add(c.Identify.Wikidata == "", "Wikidata: off; it helps to tell the cuts of a movie apart (identify.wikidata_url)")
	if c.Fanart.URL == "" {
		add(true, "fanart.tv: off; it has posters, backdrops and logos (fanart.url)")
	} else if key, err := c.Fanart.Key(); err == nil {
		add(key == "", "personal fanart.tv key: none, so new pictures are available later (fanart.api_key_file)")
	}
	if c.AcoustID.URL == "" {
		add(true, "AcoustID: off; it recognizes CDs by their sound (acoustid.url)")
	} else if key, err := c.AcoustID.Key(); err == nil && now.Before(acoustIDKeyRequired) {
		add(key == "", "AcoustID key: none; needed from 2027 on to recognize CDs by their sound; "+acoustIDKeyHint)
	}
	add(c.GnuDB.URL == "" || c.GnuDB.Email == "", "GnuDB: off; it knows further CDs, but gets to see your e-mail address (gnudb.email)")
	add(c.Jellyfin.URL == "", "Jellyfin: no server; it can scan its libraries when something was published (jellyfin.url)")
	if c.DesktopNotifications {
		_, err := exec.LookPath("notify-send")
		add(err != nil, "notify-send: not found, so there are no popups on the desktop (desktop_notifications)")
	}
	return out
}
