package media

import (
	"os/exec"
	"testing"
)

// The menus of some discs are titles with a few frames and a lot of audio.
func TestFramesStill(t *testing.T) {
	for _, x := range []struct {
		name, seconds, count string
		pictures             int
		still                bool
	}{
		{"still", "0.32", "8", 1, true},
		{"video", "100", "2500", 3, false},
	} {
		path := t.TempDir() + "/" + x.name + ".mkv"
		if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-t", x.seconds, "-i", "color=s=64x36:r=25",
			"-f", "lavfi", "-t", "100", "-i", "sine=r=48000", "-map", "0", "-map", "1", "-c:v", "mpeg2video", "-c:a", "ac3",
			"-metadata:s:v:0", "NUMBER_OF_FRAMES-eng="+x.count, path).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		info, err := Probe(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Still() != x.still {
			t.Errorf("%s: still is %v", x.name, !x.still)
		}
		frames, err := Frames(t.Context(), path, 3)
		if err != nil || len(frames) != x.pictures {
			t.Errorf("%s: %d pictures, %v", x.name, len(frames), err)
		}
	}
}
