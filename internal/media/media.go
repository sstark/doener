// Package media wraps ffmpeg, ffprobe and flac.
package media

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type Stream struct {
	Index         int               `json:"index"`
	Type          string            `json:"codec_type"`
	Codec         string            `json:"codec_name"`
	Width         int               `json:"width"`
	Height        int               `json:"height"`
	ColorTransfer string            `json:"color_transfer"`
	Tags          map[string]string `json:"tags"`
}

type Info struct {
	Seconds float64
	Streams []Stream
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 500 {
			msg = msg[len(msg)-500:]
		}
		return nil, fmt.Errorf("%s: %w: %s", name, err, msg)
	}
	return out, nil
}

func Probe(ctx context.Context, path string) (*Info, error) {
	b, err := run(ctx, "ffprobe", "-v", "error", "-of", "json", "-show_format", "-show_streams", path)
	if err != nil {
		return nil, err
	}
	var r struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []Stream `json:"streams"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	sec, _ := strconv.ParseFloat(r.Format.Duration, 64)
	return &Info{sec, r.Streams}, nil
}

// ISO 639-1 to the codes used in Matroska files.
var languages = map[string][]string{
	"en": {"eng"}, "de": {"ger", "deu"}, "fr": {"fre", "fra"}, "es": {"spa"}, "it": {"ita"},
	"nl": {"dut", "nld"}, "pt": {"por"}, "sv": {"swe"}, "da": {"dan"}, "no": {"nor"}, "pl": {"pol"},
	"ja": {"jpn"}, "fi": {"fin"}, "cs": {"cze", "ces"}, "ru": {"rus"},
}

// subtitle picks a picture or text subtitle: preferred language, then English,
// then anything. It returns the position among the subtitle streams, or -1.
func (i *Info) subtitle(language string) (pos int, bitmap bool) {
	short, _, _ := strings.Cut(language, "-")
	best, bestRank := -1, 99
	n := 0
	for _, s := range i.Streams {
		if s.Type != "subtitle" {
			continue
		}
		rank := 2
		if lang := s.Tags["language"]; slices.Contains(languages[short], lang) {
			rank = 0
		} else if lang == "eng" {
			rank = 1
		}
		if rank < bestRank {
			best, bestRank = n, rank
			bitmap = s.Codec == "hdmv_pgs_subtitle" || s.Codec == "dvd_subtitle"
		}
		n++
	}
	return best, bitmap
}

// spread picks n evenly distributed elements.
func spread[T any](times []T, n int) []T {
	if len(times) <= n {
		return times
	}
	out := make([]T, n)
	for i := range out {
		out[i] = times[i*len(times)/n]
	}
	return out
}

// Frames grabs n JPEG pictures, evenly spread over the title.
func Frames(ctx context.Context, path string, n int) ([][]byte, error) {
	info, err := Probe(ctx, path)
	if err != nil {
		return nil, err
	}
	var frames [][]byte
	var last error
	for i := range n {
		img, err := run(ctx, "ffmpeg", "-v", "error", "-ss", ftoa(info.Seconds*(float64(i)+0.5)/float64(n)), "-i", path,
			"-map", "0:v:0", "-vf", "scale='trunc(iw*sar/2)*2':ih,scale=768:-2", "-frames:v", "1", "-c:v", "mjpeg", "-q:v", "4", "-f", "image2pipe", "-")
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			last = err
		} else if len(img) > 0 {
			frames = append(frames, img)
		}
	}
	if len(frames) == 0 {
		return nil, errors.Join(errors.New("no pictures from "+filepath.Base(path)), last)
	}
	return frames, nil
}

func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', 3, 64) }

type EncodeOptions struct {
	Command string // HandBrakeCLI
	Args    []string
	SkipHDR bool
}

// ErrSkipped means that the file should stay as it is.
var ErrSkipped = errors.New("not encoded")

func (i *Info) count(kind string) int {
	n := 0
	for _, s := range i.Streams {
		if s.Type == kind {
			n++
		}
	}
	return n
}

var percent = regexp.MustCompile(`(\d+\.\d+) %`)

// Encode converts the video with HandBrake and keeps all other tracks.
func Encode(ctx context.Context, src, dst string, o EncodeOptions, progress func(float64)) error {
	in, err := Probe(ctx, src)
	if err != nil {
		return err
	}
	for _, s := range in.Streams {
		if s.Type == "video" && o.SkipHDR && (s.ColorTransfer == "smpte2084" || s.ColorTransfer == "arib-std-b67") {
			return fmt.Errorf("%w: HDR", ErrSkipped)
		}
	}
	args := append(slices.Clone(o.Args), "-i", src, "-o", dst, "-f", "av_mkv", "--markers",
		"--all-audio", "--audio-lang-list", "any", "--aencoder", "copy",
		"--audio-copy-mask", "aac,ac3,eac3,truehd,dts,dtshd,mp2,mp3,opus,vorbis,flac,alac", "--audio-fallback", "flac24",
		"--all-subtitles", "--subtitle-lang-list", "any", "--subtitle-default=none", // else it is marked as forced
		"--keep-aname", "--keep-subname", "--keep-metadata")
	cmd := exec.CommandContext(ctx, o.Command, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	lines := bufio.NewScanner(stdout)
	lines.Split(func(data []byte, eof bool) (int, []byte, error) { // progress comes with \r
		if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
			return i + 1, data[:i], nil
		}
		if eof && len(data) > 0 {
			return len(data), data, nil
		}
		return 0, nil, nil
	})
	for lines.Scan() {
		if m := percent.FindSubmatch(lines.Bytes()); m != nil {
			p, _ := strconv.ParseFloat(string(m[1]), 64)
			progress(p / 100)
		}
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		return fmt.Errorf("HandBrake: %w: %s", err, msg[max(0, len(msg)-500):])
	}
	// HandBrake also reports success when it encoded only a part.
	out, err := Probe(ctx, dst)
	if err != nil {
		return err
	}
	if math.Abs(in.Seconds-out.Seconds) > max(5, 0.005*in.Seconds) || out.count("video") == 0 ||
		out.count("audio") != in.count("audio") || out.count("subtitle") != in.count("subtitle") {
		return fmt.Errorf("encoding %s is incomplete: %.0f of %.0f seconds, %d of %d audio, %d of %d subtitle tracks",
			filepath.Base(src), out.Seconds, in.Seconds, out.count("audio"), in.count("audio"), out.count("subtitle"), in.count("subtitle"))
	}
	return nil
}

// Tag is one NAME=value pair.
type Tag struct{ Name, Value string }

// FLAC compresses src (WAV or FLAC) to dst with the given tags and cover.
func FLAC(ctx context.Context, src, dst string, tags []Tag, cover string) error {
	args := []string{"--silent", "--best", "--verify", "--force"}
	if strings.EqualFold(filepath.Ext(src), ".flac") {
		// Re-tagging: drop the old metadata from a copy first.
		tmp := dst + ".in.flac"
		defer os.Remove(tmp)
		if _, err := run(ctx, "cp", "--", src, tmp); err != nil {
			return err
		}
		if _, err := run(ctx, "metaflac", "--remove", "--block-type=VORBIS_COMMENT,PICTURE", tmp); err != nil {
			return err
		}
		src = tmp
	}
	for _, t := range tags {
		if t.Value != "" {
			args = append(args, "--tag="+t.Name+"="+t.Value)
		}
	}
	if cover != "" {
		args = append(args, "--picture="+cover)
	}
	_, err := run(ctx, "flac", append(args, "-o", dst, "--", src)...)
	return err
}
