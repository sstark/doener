package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrNoSubtitles means that there is no dialogue to read.
var ErrNoSubtitles = errors.New("no subtitles")

const linesPerSheet = 8

// Subtitles returns a sample of about n subtitles, evenly spread over the
// whole title. Text subtitles come as text. On discs they are pictures; these
// are returned as sheets of several lines each, to be read by a vision model.
// Temporary files go to tmp.
func Subtitles(ctx context.Context, path, language, tmp string, n int) (text string, sheets [][]byte, err error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	info, err := Probe(ctx, path)
	if err != nil {
		return "", nil, err
	}
	pos, bitmap := info.subtitle(language)
	if pos < 0 {
		return "", nil, ErrNoSubtitles
	}
	// Extract the stream first: reading the whole file once is slow enough.
	dir, err := os.MkdirTemp(tmp, "subtitles-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(dir)
	stream := fmt.Sprintf("0:s:%d", pos)
	if !bitmap {
		b, err := run(ctx, "ffmpeg", "-v", "error", "-i", path, "-map", stream, "-f", "srt", "-")
		return sampleSRT(string(b), n), nil, err
	}
	sub := filepath.Join(dir, "subtitles.mkv")
	if _, err := run(ctx, "ffmpeg", "-v", "error", "-i", path, "-map", stream, "-c", "copy", sub); err != nil {
		return "", nil, err
	}
	times, err := subtitleTimes(ctx, sub)
	if err != nil {
		return "", nil, err
	}
	if len(times) == 0 {
		return "", nil, ErrNoSubtitles
	}
	times = spread(times, n)

	// Cut out the lower third, draw it on black, one picture per line, and stack
	// the lines. Anything that is done with all pictures instead of only those
	// that are kept takes very long.
	const fps = 2
	w, h := info.size()
	if s, err := Probe(ctx, sub); err == nil { // the video may have lost its black bars
		for _, s := range s.tracks("subtitle") {
			if s.Width > 0 && s.Height > 0 {
				w, h = s.Width, s.Height
			}
		}
	}
	top := h * 66 / 100
	var pick []string
	last := -1
	for _, t := range times {
		if frame := int((t + 0.4) * fps); frame > last {
			pick = append(pick, fmt.Sprintf("eq(n,%d)", frame))
			last = frame
		}
	}
	// ffmpeg limits the depth of an expression, so add them up in groups.
	var groups []string
	for g := range slices.Chunk(pick, 20) {
		groups = append(groups, "("+strings.Join(g, "+")+")")
	}
	filter := fmt.Sprintf("color=black:s=%dx%d:r=%d:d=%.0f,select='%s'[bg];[0:s:0]crop=iw:%[2]d:0:%[6]d[text];[bg][text]overlay=eof_action=pass:format=rgb,scale=960:-2,tile=1x%[7]d",
		w, h-top, fps, times[len(times)-1]+3, strings.Join(groups, "+"), top, linesPerSheet)
	script := filepath.Join(dir, "filter")
	if err := os.WriteFile(script, []byte(filter), 0o600); err != nil {
		return "", nil, err
	}
	if _, err := run(ctx, "ffmpeg", "-v", "error", "-i", sub, "-/filter_complex", script,
		"-fps_mode", "passthrough", "-c:v", "mjpeg", "-q:v", "4", filepath.Join(dir, "%03d.jpg")); err != nil {
		return "", nil, err
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*.jpg"))
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return "", nil, err
		}
		sheets = append(sheets, b)
	}
	return "", sheets, nil
}

func (i *Info) size() (w, h int) {
	for _, s := range i.Streams {
		if s.Type == "video" && s.Width > 0 {
			return s.Width, s.Height
		}
	}
	return 1920, 1080
}

// subtitleTimes returns when subtitles appear.
func subtitleTimes(ctx context.Context, path string) ([]float64, error) {
	b, err := run(ctx, "ffprobe", "-v", "error", "-select_streams", "s:0",
		"-show_entries", "packet=pts_time,size", "-of", "csv=p=0", path)
	if err != nil {
		return nil, err
	}
	var times []float64
	for line := range strings.Lines(string(b)) {
		f := strings.Split(strings.TrimSpace(line), ",")
		if len(f) < 2 {
			continue
		}
		t, err1 := strconv.ParseFloat(f[0], 64)
		size, err2 := strconv.Atoi(f[1])
		// Blu-ray subtitles are cleared by tiny packets.
		if err1 == nil && err2 == nil && size > 100 {
			times = append(times, t)
		}
	}
	return times, nil
}

// sampleSRT keeps the text of n subtitles.
func sampleSRT(srt string, n int) string {
	var lines []string
	for block := range strings.SplitSeq(strings.ReplaceAll(srt, "\r", ""), "\n\n") {
		_, text, ok := strings.Cut(block, " --> ")
		if !ok {
			continue
		}
		if _, text, ok = strings.Cut(text, "\n"); ok && strings.TrimSpace(text) != "" {
			lines = append(lines, strings.Join(strings.Fields(text), " "))
		}
	}
	var b bytes.Buffer
	for _, l := range spread(lines, n) {
		b.WriteString(l + "\n")
	}
	return b.String()
}
