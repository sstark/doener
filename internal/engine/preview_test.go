package engine

import (
	"fmt"
	"os"
	"os/exec"
	"testing"

	"github.com/sstark/doener/internal/job"
)

// Long titles that are only a still picture must not displace the real ones.
func TestStripsSkipStills(t *testing.T) {
	j := &job.Job{ID: "test", Dir: t.TempDir()}
	if err := os.Mkdir(j.Dir+"/"+previewDir, 0o755); err != nil {
		t.Fatal(err)
	}
	add := func(title int, video, audio, count string, seconds float64) {
		name := fmt.Sprintf("t%02d.mkv", title)
		if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-t", video, "-i", "color=s=64x36:r=25",
			"-f", "lavfi", "-t", audio, "-i", "sine=r=48000", "-map", "0", "-map", "1", "-c:v", "mpeg2video", "-c:a", "ac3",
			"-metadata:s:v:0", "NUMBER_OF_FRAMES-eng="+count, j.Dir+"/"+name).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		j.Files = append(j.Files, job.File{Name: name, Title: title, Seconds: seconds})
	}
	for i := range 10 {
		add(i, "0.32", "100", "8", 100)
	}
	add(10, "10", "10", "250", 10)
	strips(t.Context(), j)
	for _, f := range j.Files {
		if got, want := exists(TitlePreview(j, f.Title)), f.Title == 10; got != want {
			t.Errorf("title %d: preview is %v", f.Title, got)
		}
	}
}
