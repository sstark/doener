package media

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"os"
	"path/filepath"
)

// OpeningCredits returns pictures of the beginning of a title, where the names
// are. Each is a sheet of several frames, to be read by a vision model.
// Temporary files go to tmp.
func OpeningCredits(ctx context.Context, path, tmp string) ([][]byte, error) {
	// They often run on over the first scenes.
	return credits(ctx, path, tmp, func(total float64) (from, length, every float64) {
		return 0, min(300, total/2), 3
	})
}

// ClosingCredits does the same for the end. Sheets that are mostly black come
// first, as they are the most likely to have names.
func ClosingCredits(ctx context.Context, path, tmp string) ([][]byte, error) {
	// These are shown for a shorter time.
	sheets, err := credits(ctx, path, tmp, func(total float64) (from, length, every float64) {
		length = min(180, total/2)
		return total - length, length, 2.5
	})
	var black, others [][]byte
	for _, s := range sheets {
		if mostlyBlack(s) {
			black = append(black, s)
		} else {
			others = append(others, s)
		}
	}
	return append(black, others...), err
}

func credits(ctx context.Context, path, tmp string, part func(total float64) (from, length, every float64)) (sheets [][]byte, err error) {
	info, err := Probe(ctx, path)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(tmp, "credits-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	from, length, every := part(info.Seconds)
	// Frames that no other one needs are skipped, which is a lot faster.
	args := []string{"-v", "error", "-nostdin", "-y", "-skip_frame", "noref", "-ss", ftoa(from), "-t", ftoa(length), "-i", path, "-map", "0:v:0",
		"-vf", fmt.Sprintf("fps=1/%g,scale='trunc(iw*sar/2)*2':ih,setsar=1,scale=800:-2,tile=2x3", every),
		"-c:v", "mjpeg", "-q:v", "4", filepath.Join(dir, "%03d.jpg")}
	// A graphics card is several times faster, but it may not work with every video.
	_, err = run(ctx, "ffmpeg", append([]string{"-hwaccel", "auto"}, args...)...)
	if err != nil && ctx.Err() == nil {
		_, err = run(ctx, "ffmpeg", args...)
	}
	if err != nil {
		return nil, err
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

// mostlyBlack tells whether a picture could be text on black.
func mostlyBlack(picture []byte) bool {
	img, err := jpeg.Decode(bytes.NewReader(picture))
	if err != nil {
		return false
	}
	black, all := 0, 0
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y += 8 {
		for x := b.Min.X; x < b.Max.X; x += 8 {
			r, g, b, _ := img.At(x, y).RGBA()
			if max(r, g, b) < 0x1800 {
				black++
			}
			all++
		}
	}
	return black*10 >= all*8
}
