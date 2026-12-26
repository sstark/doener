// Package termimg shows pictures with the kitty graphics protocol, also inside
// tmux. They are made of placeholder characters, so they scroll and redraw like
// text.
package termimg

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// Terminal is one that can show pictures.
type Terminal struct {
	cols         int // width of the window
	cellW, cellH int // pixels
	tmux         bool
}

// Detect returns the terminal behind a file, or an error that tells why it
// can't show pictures.
func Detect(f *os.File) (*Terminal, error) {
	size, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
	if err != nil {
		return nil, errors.New("this is no terminal")
	}
	t := &Terminal{cols: 80, cellW: 10, cellH: 20}
	if size.Col > 0 {
		t.cols = int(size.Col)
	}
	if size.Col > 0 && size.Row > 0 && size.Xpixel >= size.Col && size.Ypixel >= size.Row {
		t.cellW, t.cellH = int(size.Xpixel/size.Col), int(size.Ypixel/size.Row)
	}
	if os.Getenv("TMUX") != "" {
		// $TERM is the one of tmux itself here. What counts is the terminal around
		// it: its $TERM, and what it says it is, which tmux has asked already.
		out, err := exec.Command("tmux", "display-message", "-p", "-t", os.Getenv("TMUX_PANE"), "#{allow-passthrough} #{client_termname} #{client_termtype}").Output()
		if err != nil {
			return nil, fmt.Errorf("asking tmux for the terminal: %w", err)
		}
		passthrough, outer, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
		if !supported(outer) {
			return nil, errUnsupported
		}
		if passthrough != "on" && passthrough != "all" {
			return nil, errors.New("tmux needs: set -g allow-passthrough on")
		}
		t.tmux = true
		return t, nil
	}
	// $TERM is often a generic one, for example with ssh, so ask the terminal too.
	if term := os.Getenv("TERM"); !supported(term) && (term == "" || term == "dumb" || term == "linux" || !supported(terminalVersion())) {
		return nil, errUnsupported
	}
	return t, nil
}

var errUnsupported = errors.New("only in Ghostty and kitty")

// supported tells if the name of a terminal is one that can show pictures.
// Asking for the kitty graphics protocol instead isn't enough, because others
// have it without the placeholder characters.
func supported(name string) bool {
	return strings.Contains(name, "ghostty") || strings.Contains(name, "kitty")
}

// Picture is a JPEG or PNG file with a line of text above it.
type Picture struct {
	Data    []byte
	Caption string
}

const gap = 2 // columns between pictures

// Grid prints pictures next to each other, as many as fit into a line. They get
// the given height in lines, or less if they would be too wide.
func (t *Terminal) Grid(w io.Writer, pictures []Picture, rows int) error {
	type cell struct {
		img           image.Image
		caption       string
		x, cols, rows int
		across        int
	}
	var line []cell
	flush := func() error {
		if len(line) == 0 {
			return nil
		}
		width, height := 0, 0
		var captions strings.Builder
		for _, c := range line {
			captions.WriteString(strings.Repeat(" ", c.x-utf8.RuneCountInString(captions.String())) + c.caption)
			width, height = max(width, c.x+c.cols), max(height, c.rows)
		}
		canvas := image.NewRGBA(image.Rect(0, 0, width*t.cellW, height*t.cellH))
		for _, c := range line {
			scaleInto(canvas, image.Rect(c.x*t.cellW, 0, (c.x+c.cols)*t.cellW, c.rows*t.cellH), c.img)
		}
		line = nil
		if _, err := fmt.Fprintln(w, captions.String()); err != nil {
			return err
		}
		return t.show(w, canvas, width, height)
	}
	limit := min(t.cols, len(diacritics))
	for _, p := range pictures {
		img, _, err := image.Decode(bytes.NewReader(p.Data))
		if err != nil || img.Bounds().Empty() {
			continue // a broken download is no reason to hide the others
		}
		c := cell{img: img, caption: p.Caption, rows: rows}
		if r := []rune(c.caption); len(r) > limit {
			c.caption = string(r[:limit])
		}
		aspect := float64(img.Bounds().Dx()) / float64(img.Bounds().Dy()) * float64(t.cellH) / float64(t.cellW)
		c.cols = max(1, int(math.Round(float64(rows)*aspect)))
		if c.cols > limit {
			c.cols, c.rows = limit, max(1, int(math.Round(float64(limit)/aspect)))
		}
		c.across = max(c.cols, utf8.RuneCountInString(c.caption))
		if n := len(line); n > 0 {
			c.x = line[n-1].x + line[n-1].across + gap
			if c.x+c.across > limit {
				if err := flush(); err != nil {
					return err
				}
				c.x = 0
			}
		}
		line = append(line, c)
	}
	return flush()
}

// show prints one picture that covers the given number of cells.
func (t *Terminal) show(w io.Writer, img image.Image, cols, rows int) error {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil { // the only format all of them know
		return err
	}
	// A random ID, so that pictures further up aren't replaced. The top byte
	// is a diacritic below and the low byte a color of the 256 color palette.
	// That way it also works without true color.
	high, low := 1+rand.IntN(255), 16+rand.IntN(240)
	control := fmt.Sprintf("a=T,U=1,f=100,q=2,i=%d,c=%d,r=%d,", high<<24|low, cols, rows)
	var out strings.Builder
	data := base64.StdEncoding.EncodeToString(b.Bytes())
	for len(data) > 0 {
		n := min(4096, len(data))
		more := 0
		if n < len(data) {
			more = 1
		}
		s := fmt.Sprintf("\x1b_G%sm=%d;%s\x1b\\", control, more, data[:n])
		if t.tmux {
			s = "\x1bPtmux;" + strings.ReplaceAll(s, "\x1b", "\x1b\x1b") + "\x1b\\"
		}
		out.WriteString(s)
		data, control = data[n:], ""
	}
	for r := range rows {
		fmt.Fprintf(&out, "\x1b[38;5;%dm", low)
		for c := range cols {
			out.WriteString("\U0010EEEE" + string([]rune{diacritics[r], diacritics[c], diacritics[high]}))
		}
		out.WriteString("\x1b[39m\n")
	}
	_, err := io.WriteString(w, out.String())
	return err
}

// scaleInto draws src into a part of dst. Every pixel is the average of those
// it covers.
func scaleInto(dst *image.RGBA, to image.Rectangle, src image.Image) {
	from := image.NewRGBA(image.Rect(0, 0, src.Bounds().Dx(), src.Bounds().Dy()))
	draw.Draw(from, from.Bounds(), src, src.Bounds().Min, draw.Src)
	w, h := from.Bounds().Dx(), from.Bounds().Dy()
	for y := range to.Dy() {
		y0 := y * h / to.Dy()
		y1 := max(y0+1, (y+1)*h/to.Dy())
		for x := range to.Dx() {
			x0 := x * w / to.Dx()
			x1 := max(x0+1, (x+1)*w/to.Dx())
			var sum [4]int
			for sy := y0; sy < y1; sy++ {
				row := from.Pix[from.PixOffset(x0, sy) : from.PixOffset(x1-1, sy)+4]
				for i, v := range row {
					sum[i%4] += int(v)
				}
			}
			n := (y1 - y0) * (x1 - x0)
			dst.SetRGBA(to.Min.X+x, to.Min.Y+y, color.RGBA{uint8(sum[0] / n), uint8(sum[1] / n), uint8(sum[2] / n), uint8(sum[3] / n)})
		}
	}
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
