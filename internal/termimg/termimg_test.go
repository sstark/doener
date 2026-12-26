package termimg

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"regexp"
	"strings"
	"testing"
)

func picture(t *testing.T, w, h int, c color.Color) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range w * h {
		img.Set(i%w, i/w, c)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestGrid(t *testing.T) {
	red, blue := color.RGBA{255, 0, 0, 255}, color.RGBA{0, 0, 255, 255}
	// Posters are 13 columns wide at this size, so two fit into a line.
	pics := []Picture{{picture(t, 200, 300, red), "1)"}, {[]byte("broken"), "2)"}, {picture(t, 400, 600, blue), "3)"}, {picture(t, 200, 300, red), "4)"}}
	term := &Terminal{cols: 40, cellW: 10, cellH: 20, tmux: true}
	var b bytes.Buffer
	if err := term.Grid(&b, pics, 10); err != nil {
		t.Fatal(err)
	}
	wrapped := regexp.MustCompile(`(?s)\x1bPtmux;\x1b\x1b_G([^;]*);([^\x1b]*)\x1b\x1b\\\x1b\\`)
	text := wrapped.ReplaceAllString(b.String(), "")
	if strings.Contains(text, "\x1bP") || strings.Contains(text, "_G") {
		t.Error("a sequence isn't wrapped for tmux")
	}
	lines := strings.Split(text, "\n")
	if len(lines) != 2*(1+10)+1 || lines[0] != "1)"+strings.Repeat(" ", 13)+"3)" || lines[11] != "4)" {
		t.Fatalf("%q", lines)
	}
	if n := strings.Count(lines[1], "\U0010EEEE"); n != 28 {
		t.Errorf("%d columns", n)
	}

	var data string
	for i, m := range wrapped.FindAllStringSubmatch(b.String(), -1) {
		if i > 0 && strings.Contains(m[1], "a=T") {
			break // the second line
		}
		data += m[2]
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if s := img.Bounds().Size(); s != image.Pt(280, 200) {
		t.Error(s)
	}
	for x, want := range map[int]color.RGBA{5: red, 140: {}, 275: blue} {
		if got := color.RGBAModel.Convert(img.At(x, 100)); got != want {
			t.Errorf("pixel %d is %v", x, got)
		}
	}
}

func TestTooWide(t *testing.T) {
	term := &Terminal{cols: 50, cellW: 10, cellH: 20}
	var b bytes.Buffer
	if err := term.Grid(&b, []Picture{{picture(t, 1000, 100, color.White), "x"}}, 6); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "c=50,r=3,") {
		t.Errorf("%.80q", b.String())
	}
}
