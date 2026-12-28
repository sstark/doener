package media

import (
	"os/exec"
	"strings"
	"testing"
)

func TestOCR(t *testing.T) {
	if !HasOCR() {
		t.Skip("tesseract is not installed")
	}
	var pictures [][]byte
	for _, name := range []string{"GEMMA WHELAN", "RALPH INESON"} {
		b, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i",
			"color=black:s=800x450,drawtext=text='"+name+"':fontcolor=white:fontsize=30:x=250:y=200", "-frames:v", "1", "-c:v", "mjpeg", "-strict", "-1", "-f", "image2pipe", "-").Output()
		if err != nil {
			t.Skip("ffmpeg can't draw text here")
		}
		pictures = append(pictures, b)
	}
	text, err := OCR(t.Context(), pictures)
	if err != nil || !strings.Contains(text, "GEMMA WHELAN") || !strings.Contains(text, "RALPH INESON") {
		t.Errorf("%q, %v", text, err)
	}
}
