// Package termimg shows pictures in terminals that support the kitty graphics
// protocol, such as Ghostty, kitty and WezTerm.
package termimg

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"strings"
)

// Supported guesses from the environment. In tmux the protocol needs special
// settings, so it counts as unsupported.
func Supported() bool {
	if os.Getenv("TMUX") != "" {
		return false
	}
	term, program := os.Getenv("TERM"), strings.ToLower(os.Getenv("TERM_PROGRAM"))
	return strings.Contains(term, "ghostty") || strings.Contains(term, "kitty") || os.Getenv("KITTY_WINDOW_ID") != "" ||
		program == "ghostty" || program == "wezterm"
}

// Show prints a JPEG or PNG picture, scaled to a height in lines.
func Show(w io.Writer, picture []byte, rows int) error {
	img, _, err := image.Decode(bytes.NewReader(picture))
	if err != nil {
		return err
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil { // the only format all of them know
		return err
	}
	data := base64.StdEncoding.EncodeToString(b.Bytes())
	control := fmt.Sprintf("a=T,f=100,q=2,r=%d,", rows)
	for len(data) > 0 {
		n := min(4096, len(data))
		more := 0
		if n < len(data) {
			more = 1
		}
		if _, err := fmt.Fprintf(w, "\x1b_G%sm=%d;%s\x1b\\", control, more, data[:n]); err != nil {
			return err
		}
		data, control = data[n:], ""
	}
	_, err = fmt.Fprintln(w)
	return err
}

// Join puts pictures of the same height next to each other.
func Join(pictures [][]byte) (image.Image, error) {
	var all []image.Image
	width, height := 0, 0
	for _, p := range pictures {
		img, _, err := image.Decode(bytes.NewReader(p))
		if err != nil {
			return nil, err
		}
		all = append(all, img)
		width += img.Bounds().Dx() + 4
		height = max(height, img.Bounds().Dy())
	}
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	x := 0
	for _, img := range all {
		b := img.Bounds()
		draw.Draw(out, image.Rect(x, 0, x+b.Dx(), b.Dy()), img, b.Min, draw.Src)
		x += b.Dx() + 4
	}
	return out, nil
}
