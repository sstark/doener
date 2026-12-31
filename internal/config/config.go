// Package config loads the TOML configuration.
package config

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// Example is the commented default configuration, written by "config init".
//
//go:embed example.toml
var Example string

type Config struct {
	StateDir             string   `toml:"state_dir"`
	StagingDir           string   `toml:"staging_dir"`
	Drives               []string `toml:"drives"`
	Eject                bool     `toml:"eject"`
	SkipDuplicates       bool     `toml:"skip_duplicates"`
	Record               bool     `toml:"record"`
	MinFreeGB            int      `toml:"min_free_gb"`
	NotifyCommand        []string `toml:"notify_command"`
	DesktopNotifications bool     `toml:"desktop_notifications"`

	MakeMKV        MakeMKV        `toml:"makemkv"`
	CD             CD             `toml:"cd"`
	Library        Library        `toml:"library"`
	Languages      Languages      `toml:"languages"`
	TMDB           TMDB           `toml:"tmdb"`
	Fanart         Fanart         `toml:"fanart"`
	MusicBrainz    MusicBrainz    `toml:"musicbrainz"`
	AI             AI             `toml:"ai"`
	Identify       Identify       `toml:"identify"`
	GnuDB          GnuDB          `toml:"gnudb"`
	AcoustID       AcoustID       `toml:"acoustid"`
	Encode         Encode         `toml:"encode"`
	Jellyfin       Jellyfin       `toml:"jellyfin"`
	Audiobookshelf Audiobookshelf `toml:"audiobookshelf"`
}

type MakeMKV struct {
	Command         string `toml:"command"`
	KeyFile         string `toml:"key_file"`
	MinLength       int    `toml:"min_length"`
	StallMinutes    int    `toml:"stall_minutes"`
	MaxPermutations int    `toml:"max_permutations"`
	CopyFirst       bool   `toml:"copy_first"`
}

type CD struct {
	Command      string `toml:"command"`
	TrackMinutes int    `toml:"track_minutes"`
}

type Library struct {
	Movies string `toml:"movies"`
	Shows  string `toml:"shows"`
	Music  string `toml:"music"`
	// Optional, "" = file them as music.
	Audiobooks string `toml:"audiobooks"`
	Movie      string `toml:"movie_name"`
	Episode    string `toml:"episode_name"`
	Track      string `toml:"track_name"`
	Audiobook  string `toml:"audiobook_name"`

	AutoPublish bool `toml:"auto_publish"`
	MovieExtras bool `toml:"movie_extras"`
	ShowExtras  bool `toml:"show_extras"`
}

type Languages struct {
	OnlyUsual bool     `toml:"only_usual"`
	MaxAudio  int      `toml:"max_audio"`
	Usual     []string `toml:"usual"`
}

type TMDB struct {
	APIKey     string `toml:"api_key"`
	APIKeyFile string `toml:"api_key_file"`
	Language   string `toml:"language"`
	URL        string `toml:"url"`
}

type Fanart struct {
	APIKey     string `toml:"api_key"`
	APIKeyFile string `toml:"api_key_file"`
	URL        string `toml:"url"`
}

type Jellyfin struct {
	URL        string `toml:"url"`
	APIKey     string `toml:"api_key"`
	APIKeyFile string `toml:"api_key_file"`
}

type Audiobookshelf struct {
	URL        string `toml:"url"`
	APIKey     string `toml:"api_key"`
	APIKeyFile string `toml:"api_key_file"`
}

type MusicBrainz struct {
	URL         string   `toml:"url"`
	CoverArtURL string   `toml:"cover_art_url"`
	Countries   []string `toml:"countries"`
}

type GnuDB struct {
	URL   string `toml:"url"`
	Email string `toml:"email"`
}

type AcoustID struct {
	UserKeyFile string `toml:"user_key_file"`
	URL         string `toml:"url"`
}

// Key returns the user key, or "" if there is none.
func (a AcoustID) Key() (string, error) { return secret("ACOUSTID_USER_KEY", "", a.UserKeyFile) }

type AI struct {
	Enabled       bool    `toml:"enabled"`
	URL           string  `toml:"url"`
	Model         string  `toml:"model"`
	Frames        int     `toml:"frames"`
	MinConfidence float64 `toml:"min_confidence"`
}

type Identify struct {
	TrustDiscOrder bool   `toml:"trust_disc_order"`
	TheDiscDB      string `toml:"thediscdb_url"`
	Wikidata       string `toml:"wikidata_url"`
}

type Encode struct {
	Enabled       bool     `toml:"enabled"`
	Command       string   `toml:"command"`
	Passthrough   []string `toml:"passthrough"`
	Encoder       string   `toml:"encoder"`
	Preset        string   `toml:"encoder_preset"`
	Profile       string   `toml:"encoder_profile"`
	QualitySD     float64  `toml:"quality_sd"`
	QualityHD     float64  `toml:"quality_hd"`
	QualityUHD    float64  `toml:"quality_uhd"`
	Audio         string   `toml:"audio"`
	AudioBitrate  int      `toml:"audio_bitrate"`
	StereoBitrate int      `toml:"audio_bitrate_stereo"`
	Deinterlace   bool     `toml:"deinterlace"`
	ExtraArgs     []string `toml:"extra_args"`
	SkipHDR       bool     `toml:"skip_hdr"`
	OriginalDir   string   `toml:"original_dir"`
}

func xdg(env, fallback string) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, fallback)
}

// DefaultPath is where the configuration is looked for.
func DefaultPath() string {
	return filepath.Join(xdg("XDG_CONFIG_HOME", ".config"), "doener", "config.toml")
}

// Load reads path on top of the defaults. A missing file is only an error if
// the path was given explicitly.
func Load(path string, explicit bool) (*Config, error) {
	var c Config
	// The example doubles as the defaults, so the two can't drift apart.
	if _, err := toml.Decode(Example, &c); err != nil {
		return nil, fmt.Errorf("built-in defaults: %w", err)
	}
	md, err := toml.DecodeFile(path, &c)
	switch {
	case errors.Is(err, fs.ErrNotExist) && !explicit:
	case err != nil:
		return nil, fmt.Errorf("config %s: %w", path, err)
	default:
		if u := md.Undecoded(); len(u) > 0 {
			return nil, fmt.Errorf("config %s: unknown setting %q", path, u[0].String())
		}
	}
	if c.StateDir == "" {
		c.StateDir = filepath.Join(xdg("XDG_STATE_HOME", ".local/state"), "doener")
	}
	if c.StagingDir == "" {
		c.StagingDir = filepath.Join(xdg("XDG_DATA_HOME", ".local/share"), "doener", "staging")
	}
	for _, p := range []*string{&c.StateDir, &c.StagingDir, &c.Library.Movies, &c.Library.Shows,
		&c.Library.Music, &c.Library.Audiobooks, &c.Encode.OriginalDir, &c.TMDB.APIKeyFile, &c.Fanart.APIKeyFile, &c.MakeMKV.KeyFile,
		&c.AcoustID.UserKeyFile, &c.Jellyfin.APIKeyFile, &c.Audiobookshelf.APIKeyFile} {
		if *p, err = expand(*p); err != nil {
			return nil, err
		}
	}
	if e := c.Encode; e.Audio != "copy" && (e.Audio == "" || e.AudioBitrate <= 0 || e.StereoBitrate <= 0) {
		return nil, errors.New("config: encode.audio needs an encoder and bitrates, or \"copy\"")
	}
	for _, p := range c.Encode.Passthrough {
		if p != "dvd" && p != "bluray" && p != "uhd" {
			return nil, fmt.Errorf(`config: encode.passthrough: %q is not one of "dvd", "bluray", "uhd"`, p)
		}
	}
	for _, work := range []string{c.StateDir, c.StagingDir, c.Encode.OriginalDir} {
		for _, lib := range []string{c.Library.Movies, c.Library.Shows, c.Library.Music, c.Library.Audiobooks} {
			if work != "" && lib != "" && inside(work, lib) {
				return nil, fmt.Errorf("config: %s is inside the library %s; doener must not work there", work, lib)
			}
		}
	}
	return &c, nil
}

// inside reports whether path is dir or below it, also through symlinks.
func inside(path, dir string) bool {
	resolve := func(p string) string {
		// The end of the path may not exist yet.
		rest := ""
		for q := p; ; q = filepath.Dir(q) {
			if r, err := filepath.EvalSymlinks(q); err == nil {
				return filepath.Join(r, rest)
			}
			if q == filepath.Dir(q) {
				return p
			}
			rest = filepath.Join(filepath.Base(q), rest)
		}
	}
	rel, err := filepath.Rel(resolve(dir), resolve(path))
	return err == nil && filepath.IsLocal(rel)
}

func expand(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(home, p[1:])
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("config: path %q must be absolute", p)
	}
	return filepath.Clean(p), nil
}

// secret returns the environment variable, the value or the file's content.
func secret(env, value, file string) (string, error) {
	if v := os.Getenv(env); v != "" {
		return v, nil
	}
	if value != "" || file == "" {
		return value, nil
	}
	return ReadSecret(file)
}

// ReadSecret reads a file that holds nothing but a key.
func ReadSecret(file string) (string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "", fmt.Errorf("%s is empty", file)
	}
	return s, nil
}

// Key returns the TMDB key, or "" if there is none.
func (t TMDB) Key() (string, error) { return secret("TMDB_API_KEY", t.APIKey, t.APIKeyFile) }

// Key returns the personal fanart.tv key, or "" if there is none.
func (f Fanart) Key() (string, error) { return secret("FANART_API_KEY", f.APIKey, f.APIKeyFile) }

// Key returns the API key of the Jellyfin server, or "" if there is none.
func (j Jellyfin) Key() (string, error) { return secret("JELLYFIN_API_KEY", j.APIKey, j.APIKeyFile) }

// Key returns the API key of the Audiobookshelf server, or "" if there is none.
func (a Audiobookshelf) Key() (string, error) {
	return secret("AUDIOBOOKSHELF_API_KEY", a.APIKey, a.APIKeyFile)
}
