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

	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/record"
)

type Stream struct {
	Index       int    `json:"index"`
	Type        string `json:"codec_type"`
	Codec       string `json:"codec_name"`
	Profile     string `json:"profile"`
	Channels    int    `json:"channels"`
	BitRate     string `json:"bit_rate"` // often unknown
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Disposition struct {
		Default int `json:"default"`
	} `json:"disposition"`
	ColorTransfer string            `json:"color_transfer"`
	Tags          map[string]string `json:"tags"`
}

type Info struct {
	Seconds float64
	Streams []Stream
	Tags    map[string]string // of the file, with names in lower case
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
		recordFailure(ctx, name, args, err, stderr.String())
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 800 { // the cause usually comes first
			msg = msg[:500] + " [...] " + msg[len(msg)-300:]
		}
		return nil, fmt.Errorf("%s: %w: %s", name, err, msg)
	}
	return out, nil
}

// recordFailure keeps more of what a program said than fits into a message.
func recordFailure(ctx context.Context, name string, args []string, err error, stderr string) {
	const most = 32 << 10
	if len(stderr) > 2*most {
		stderr = stderr[:most] + "\n[...]\n" + stderr[len(stderr)-most:]
	}
	record.From(ctx).Add(record.Tools, map[string]any{"command": name, "args": args, "error": err.Error(), "stderr": stderr})
}

func Probe(ctx context.Context, path string) (*Info, error) {
	b, err := run(ctx, "ffprobe", "-v", "error", "-of", "json", "-show_format", "-show_streams", path)
	if err != nil {
		return nil, err
	}
	record.From(ctx).Add(record.Probe, map[string]any{"path": path, "output": json.RawMessage(b)})
	var r struct {
		Format struct {
			Duration string            `json:"duration"`
			Tags     map[string]string `json:"tags"`
		} `json:"format"`
		Streams []Stream `json:"streams"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	sec, _ := strconv.ParseFloat(r.Format.Duration, 64)
	tags := map[string]string{}
	for k, v := range r.Format.Tags {
		tags[strings.ToLower(k)] = v
	}
	return &Info{sec, r.Streams, tags}, nil
}

// subtitle picks a picture or text subtitle: preferred language, then English,
// then anything. It returns the position among the subtitle streams, or -1.
func (i *Info) subtitle(language string) (pos int, bitmap bool) {
	best, bestRank := -1, 99
	n := 0
	for _, s := range i.Streams {
		if s.Type != "subtitle" {
			continue
		}
		rank := 2
		if lang := Language(s.Tags["language"]); lang == Language(language) {
			rank = 0
		} else if lang == "en" {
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

// Audio lists the audio tracks.
func (i *Info) Audio() (out []job.Audio) {
	for _, s := range i.Streams {
		if s.Type != "audio" {
			continue
		}
		a := job.Audio{Language: Language(s.Tags["language"])}
		for k, v := range s.Tags { // e.g. NUMBER_OF_BYTES-eng, by MakeMKV
			if strings.HasPrefix(k, "NUMBER_OF_BYTES") {
				a.Bytes, _ = strconv.ParseInt(v, 10, 64)
			}
		}
		out = append(out, a)
	}
	return out
}

// Languages returns the languages of all tracks of a kind.
func (i *Info) Languages(kind string) map[string]bool {
	m := map[string]bool{}
	for _, s := range i.Streams {
		if l := Language(s.Tags["language"]); s.Type == kind && l != "" {
			m[l] = true
		}
	}
	return m
}

// KeepAudio copies a file without the audio in other languages. Tracks of
// undefined language are kept. If nothing has to go, it returns ErrSkipped.
func KeepAudio(ctx context.Context, src, dst string, languages []string) error {
	in, err := Probe(ctx, src)
	if err != nil {
		return err
	}
	args := []string{"-v", "error", "-nostdin", "-y", "-i", src, "-map", "0"}
	dropped, dropsDefault := 0, false
	tracks := in.Audio()
	n := -1
	for _, s := range in.Streams {
		if s.Type != "audio" {
			continue
		}
		n++
		if l := tracks[n].Language; l == "" || slices.Contains(languages, l) {
			continue
		}
		args = append(args, "-map", fmt.Sprintf("-0:a:%d", n))
		dropped++
		dropsDefault = dropsDefault || s.Disposition.Default == 1
	}
	if dropped == 0 || dropped == len(tracks) { // never leave a silent movie
		return ErrSkipped
	}
	args = append(args, "-map_metadata", "0", "-map_chapters", "0", "-c", "copy")
	if dropsDefault {
		args = append(args, "-disposition:a:0", "default")
	}
	if _, err := run(ctx, "ffmpeg", append(args, "-max_muxing_queue_size", "4096", dst)...); err != nil {
		return err
	}
	out, err := Probe(ctx, dst)
	if err != nil {
		return err
	}
	if math.Abs(in.Seconds-out.Seconds) > max(5, 0.005*in.Seconds) || len(out.Streams) != len(in.Streams)-dropped {
		return fmt.Errorf("removing audio from %s failed: %.0f of %.0f seconds, %d instead of %d tracks",
			filepath.Base(src), out.Seconds, in.Seconds, len(out.Streams), len(in.Streams)-dropped)
	}
	return nil
}

// Width returns the width of the picture.
func (i *Info) Width() int {
	w, _ := i.size()
	return w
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

// Still tells whether a title has hardly any pictures for its length. Some discs
// have hours of audio with only a menu background. MakeMKV counts the frames; if
// the number is unknown, it returns false.
func (i *Info) Still() bool {
	for _, s := range i.tracks("video") {
		for k, v := range s.Tags { // e.g. NUMBER_OF_FRAMES-eng
			if n, err := strconv.Atoi(v); err == nil && n > 0 && strings.HasPrefix(k, "NUMBER_OF_FRAMES") {
				return float64(n) < i.Seconds/10
			}
		}
	}
	return false
}

// Frames grabs n JPEG pictures, evenly spread over the title. If the video ends
// before all of them, it returns only the first picture.
func Frames(ctx context.Context, path string, n int) ([][]byte, error) {
	info, err := Probe(ctx, path)
	if err != nil {
		return nil, err
	}
	var frames [][]byte
	var last error
	for i := range n + 1 {
		at := info.Seconds * (float64(i) + 0.5) / float64(n)
		if i == n {
			if len(frames) > 0 {
				break
			}
			at = 0
		}
		img, err := run(ctx, "ffmpeg", "-v", "error", "-ss", ftoa(at), "-i", path,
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
	Command                  string // HandBrakeCLI
	Encoder, Preset, Profile string
	SD, HD, UHD              float64 // constant quality
	Deinterlace              bool
	ExtraArgs                []string
	SkipHDR                  bool
	Audio                    string // encoder, or copy
	Surround, Stereo         int    // kbit/s
}

func (o EncodeOptions) args(width int) []string {
	quality := o.HD
	if width <= 1024 {
		quality = o.SD
	} else if width > 1920 {
		quality = o.UHD
	}
	// The preset is only the basis: it doesn't scale anything down.
	args := []string{"--preset", "H.265 NVENC 2160p 4K", "--encoder", o.Encoder, "--encoder-preset", o.Preset,
		"--encoder-profile", o.Profile, "--quality", strconv.FormatFloat(quality, 'f', -1, 64)}
	if o.Deinterlace {
		args = append(args, "--comb-detect", "--decomb")
	}
	return append(args, o.ExtraArgs...)
}

// tracks returns the streams of a kind.
func (i *Info) tracks(kind string) (out []Stream) {
	for _, s := range i.Streams {
		if s.Type == kind {
			out = append(out, s)
		}
	}
	return out
}

// withoutCores returns the positions of the audio tracks to keep. A DTS-HD
// track contains a plain DTS track, which MakeMKV also saves on its own. same
// tells whether that is really what a track is: it might be a commentary.
func withoutCores(tracks []Stream, same func(hd, core int) bool) (keep []int) {
	for i, s := range tracks {
		core := s.Codec == "dts" && !strings.HasPrefix(s.Profile, "DTS-HD") && slices.ContainsFunc(tracks[:i], func(o Stream) bool {
			return o.Codec == "dts" && strings.HasPrefix(o.Profile, "DTS-HD") && Language(o.Tags["language"]) == Language(s.Tags["language"]) &&
				same(slices.IndexFunc(tracks, func(t Stream) bool { return t.Index == o.Index }), i)
		})
		if !core {
			keep = append(keep, i)
		}
	}
	return keep
}

// sameCore compares the data of two DTS tracks in several places.
func sameCore(ctx context.Context, path string, seconds float64, hd, core int) bool {
	hashes := func(track int, at float64) string {
		out, err := run(ctx, "ffmpeg", "-v", "error", "-nostdin", "-ss", ftoa(at), "-i", path, "-map", fmt.Sprintf("0:a:%d", track),
			"-c", "copy", "-bsf:a", "dca_core", "-t", "5", "-f", "framehash", "-")
		if err != nil {
			return ""
		}
		var b strings.Builder
		for line := range strings.Lines(string(out)) {
			if f := strings.Split(strings.TrimSpace(line), ","); !strings.HasPrefix(line, "#") {
				b.WriteString(f[len(f)-1])
			}
		}
		return b.String()
	}
	for _, part := range []float64{0.1, 0.3, 0.5, 0.7, 0.9} {
		a := hashes(hd, part*seconds)
		if a == "" || a != hashes(core, part*seconds) {
			return false
		}
	}
	return true
}

// audioArgs tells HandBrake what to do with the tracks at these positions.
func (o EncodeOptions) audioArgs(tracks []Stream, keep []int) []string {
	if len(keep) == 0 {
		return []string{"--audio", "none"}
	}
	var numbers, encoders, rates, mixes, names []string
	for _, i := range keep {
		s := tracks[i]
		encoder, rate, mix := o.Audio, o.Surround, "5point1"
		name := s.Tags["title"]
		switch {
		case s.Channels == 1:
			rate, mix = o.Stereo/2, "mono"
		case s.Channels == 2:
			rate, mix = o.Stereo, "stereo"
		}
		bps, _ := strconv.Atoi(s.BitRate)
		lossy := slices.Contains([]string{"ac3", "eac3", "aac", "mp3", "opus", "vorbis"}, s.Codec)
		if encoder == "copy" || lossy && bps > 0 && bps <= rate*1100 { // nothing to gain
			encoder, rate, mix = "copy", 0, "none"
		} else if s.Channels > 6 {
			name = strings.NewReplacer("7.1", "5.1", "6.1", "5.1").Replace(name)
		}
		numbers = append(numbers, strconv.Itoa(i+1))
		encoders = append(encoders, encoder)
		rates = append(rates, strconv.Itoa(rate))
		mixes = append(mixes, mix)
		names = append(names, strings.ReplaceAll(name, ",", ";")) // HandBrake splits at commas
	}
	list := func(s []string) string { return strings.Join(s, ",") }
	args := []string{"--audio", list(numbers), "--aencoder", list(encoders), "--aname", list(names),
		"--audio-copy-mask", "aac,ac3,eac3,truehd,dts,dtshd,mp2,mp3,opus,vorbis,flac,alac", "--audio-fallback", "flac24"}
	if o.Audio != "copy" {
		args = append(args, "--ab", list(rates), "--mixdown", list(mixes))
	}
	return args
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

// Encode converts video and audio with HandBrake. Duplicate audio tracks are
// removed, everything else is kept.
func Encode(ctx context.Context, src, dst string, o EncodeOptions, progress func(float64)) error {
	in, err := Probe(ctx, src)
	if err != nil {
		return err
	}
	width, _ := in.size()
	for _, s := range in.Streams {
		if s.Type == "video" && o.SkipHDR && (s.ColorTransfer == "smpte2084" || s.ColorTransfer == "arib-std-b67") {
			return fmt.Errorf("%w: HDR", ErrSkipped)
		}
	}
	tracks := in.tracks("audio")
	keep := withoutCores(tracks, func(hd, core int) bool { return sameCore(ctx, src, in.Seconds, hd, core) })
	if ctx.Err() != nil {
		return ctx.Err()
	}
	args := append(o.args(width), o.audioArgs(tracks, keep)...)
	args = append(args, "-i", src, "-o", dst, "-f", "av_mkv", "--markers",
		"--all-subtitles", "--subtitle-lang-list", "any", "--subtitle-default=none") // else it is marked as forced
	// Before 1.10 (Debian 13), HandBrake always did this and had no option for it.
	help, _ := exec.CommandContext(ctx, o.Command, "--help").Output()
	for _, option := range []string{"--keep-subname", "--keep-metadata"} {
		if bytes.Contains(help, []byte(" "+option+" ")) {
			args = append(args, option)
		}
	}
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
		recordFailure(ctx, o.Command, args, err, stderr.String())
		msg := strings.TrimSpace(stderr.String())
		return fmt.Errorf("HandBrake: %w: %s", err, msg[max(0, len(msg)-500):])
	}
	// HandBrake also reports success when it encoded only a part.
	out, err := Probe(ctx, dst)
	if err != nil {
		return err
	}
	if math.Abs(in.Seconds-out.Seconds) > max(5, 0.005*in.Seconds) || out.count("video") == 0 ||
		out.count("audio") != len(keep) || out.count("subtitle") != in.count("subtitle") {
		return fmt.Errorf("encoding %s is incomplete: %.0f of %.0f seconds, %d of %d audio, %d of %d subtitle tracks",
			filepath.Base(src), out.Seconds, in.Seconds, out.count("audio"), len(keep), out.count("subtitle"), in.count("subtitle"))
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
