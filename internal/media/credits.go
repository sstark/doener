package media

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

// Credits returns pictures of the beginning and the end of a title, where the
// names are. Each is a sheet of several frames, to be read by a vision model.
// Temporary files go to tmp.
func Credits(ctx context.Context, path, tmp string) (sheets [][]byte, err error) {
	info, err := Probe(ctx, path)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(tmp, "credits-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	// The opening credits often run on over the first scenes. Those at the end
	// are shown for a shorter time.
	opening, closing := min(300, info.Seconds/2), min(180, info.Seconds/2)
	for i, part := range []struct{ from, length, every float64 }{
		{0, opening, 3},
		{info.Seconds - closing, closing, 2.5},
	} {
		args := []string{"-v", "error", "-y", "-ss", ftoa(part.from), "-t", ftoa(part.length), "-i", path, "-map", "0:v:0",
			"-vf", fmt.Sprintf("fps=1/%g,scale='trunc(iw*sar/2)*2':ih,setsar=1,scale=800:-2,tile=2x3", part.every),
			"-c:v", "mjpeg", "-q:v", "4", filepath.Join(dir, fmt.Sprintf("%d-%%03d.jpg", i))}
		// A graphics card is several times faster, but it may not work with every video.
		_, err := run(ctx, "ffmpeg", append([]string{"-hwaccel", "auto"}, args...)...)
		if err != nil && ctx.Err() == nil {
			_, err = run(ctx, "ffmpeg", args...)
		}
		if err != nil {
			return nil, err
		}
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*.jpg"))
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		sheets = append(sheets, b)
	}
	return sheets, nil
}
