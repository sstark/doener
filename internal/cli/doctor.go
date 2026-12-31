package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sstark/doener/internal/audiobookshelf"
	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/drive"
	"github.com/sstark/doener/internal/engine"
	"github.com/sstark/doener/internal/jellyfin"
	"github.com/sstark/doener/internal/kernlog"
	"github.com/sstark/doener/internal/library"
	"github.com/sstark/doener/internal/llm"
	"github.com/sstark/doener/internal/media"
	"github.com/sstark/doener/internal/termimg"
)

func (b *builder) addDoctor() {
	b.add("setup", &cobra.Command{Use: "doctor", Short: "Check the setup", Args: cobra.NoArgs},
		func(a *app, cmd *cobra.Command, _ []string) error {
			ctx, stop := interruptible(cmd)
			defer stop()
			return a.doctor(ctx)
		})
}

func (a *app) doctor(ctx context.Context) error {
	bad := 0
	check := func(what string, err error) {
		if err != nil {
			bad++
			fmt.Printf("✗ %s: %v\n", what, err)
			return
		}
		fmt.Println("✓", what)
	}
	for _, t := range engine.Tools(a.config) {
		_, err := exec.LookPath(t)
		check(t, err)
	}
	if media.HasOCR() { // otherwise it is listed as optional
		check("tesseract", nil)
	}
	drives := a.config.Drives
	if len(drives) == 0 {
		drives = drive.Detect()
	}
	if len(drives) == 0 {
		check("optical drive", errors.New("none found"))
	}
	for _, d := range drives {
		_, err := drive.Status(d)
		check("drive "+d, err)
	}
	check("staging "+a.config.StagingDir, os.MkdirAll(a.config.StagingDir, 0o755))
	check("movies "+a.config.Library.Movies, library.CheckRoot(a.config.Library.Movies))
	check("shows "+a.config.Library.Shows, library.CheckRoot(a.config.Library.Shows))
	check("music "+a.config.Library.Music, library.CheckRoot(a.config.Library.Music))
	if dir := a.config.Library.Audiobooks; dir != "" {
		check("audiobooks "+dir, library.CheckRoot(dir))
	}
	key, err := a.config.TMDB.Key()
	if err == nil && key == "" {
		err = errors.New("missing; movies and shows have to be entered by hand")
	}
	check("TMDB key", err)
	if key, err := a.config.Fanart.Key(); a.config.Fanart.URL != "" && (err != nil || key != "") {
		check("personal fanart.tv key", err)
	}
	now := time.Now()
	if a.config.AcoustID.URL != "" {
		key, _ := a.config.AcoustID.Key()
		if err := checkAcoustIDKey(a.config, now); err != nil || key != "" {
			check("AcoustID key", err)
		}
	}
	if f := a.config.MakeMKV.KeyFile; f != "" {
		_, err := config.ReadSecret(f)
		check("MakeMKV key file", err)
	}
	if c := a.config.Encode; c.Enabled {
		help, _ := exec.Command(c.Command, "--help").Output()
		var err error
		if !strings.Contains(string(help), " "+c.Encoder+"\n") {
			err = errors.New("not available in " + c.Command)
		}
		check("encoder "+c.Encoder, err)
	}
	if a.config.AI.Enabled {
		check("AI model "+a.config.AI.Model, (&llm.Client{URL: a.config.AI.URL, Model: a.config.AI.Model}).Check(ctx))
	}
	if c := a.config.Jellyfin; c.URL != "" {
		key, err := c.Key()
		if err == nil {
			var server *jellyfin.Client
			if server, err = jellyfin.New(c.URL, key); err == nil {
				err = server.Check(ctx)
			}
		}
		check("Jellyfin "+c.URL, err)
	}
	if c := a.config.Audiobookshelf; c.URL != "" {
		key, err := c.Key()
		if err == nil {
			var server *audiobookshelf.Client
			if server, err = audiobookshelf.New(c.URL, key); err == nil {
				err = server.Check(ctx)
			}
		}
		check("Audiobookshelf "+c.URL, err)
	}
	optional := unused(a.config, now)
	if !kernlog.Available(ctx) {
		optional = append(optional, "kernel log: not readable; it tells where a disc has read errors while it is still being ripped "+
			"(journalctl -k, for members of the group systemd-journal)")
	}
	if len(optional) > 0 || isTerminal(os.Stdout) {
		fmt.Println("\nOptional:")
	}
	for _, o := range optional {
		fmt.Println("-", o)
	}
	if isTerminal(os.Stdout) {
		if t, err := termimg.Detect(os.Stdout); err != nil {
			fmt.Println("- pictures: none,", err)
		} else if err := t.Grid(os.Stdout, []termimg.Picture{{Data: logoPicture, Caption: "- pictures: they work if you see the logo here"}}, 6); err != nil {
			check("pictures", err)
		}
	}
	if bad > 0 {
		return fmt.Errorf("%d problems", bad)
	}
	return nil
}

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
	add(!c.Record, "recording: off; if something goes wrong, you have to turn it on and rip the disc again for a bug report (record)")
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
	add(c.Jellyfin.URL == "", "Jellyfin: no server; it can scan its libraries when a movie or episodes were published (jellyfin.url)")
	// TODO: The part about chapters is only for a workaround. Just say that it can scan its
	// libraries, if it doesn't notice new files by itself, once this is fixed:
	// https://github.com/audiobookshelf/audiobookshelf/issues/2127
	add(c.Library.Audiobooks != "" && c.Audiobookshelf.URL == "", "Audiobookshelf: no server; it keeps incomplete chapters if the discs of an audiobook are published one by one, "+
		"unless doener can correct that; it can also scan its libraries (audiobookshelf.url)")
	add(!media.HasOCR(), "tesseract: not found; check-episodes needs it or the AI, and is slower with only the AI")
	if c.DesktopNotifications {
		_, err := exec.LookPath("notify-send")
		add(err != nil, "notify-send: not found, so there are no popups on the desktop (desktop_notifications)")
	}
	return out
}
