package media

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestMP3(t *testing.T) {
	dir := t.TempDir()
	src, pic := dir+"/a.mp3", dir+"/cover.jpg"
	for _, args := range [][]string{
		{"-f", "lavfi", "-i", "color=s=64x64", "-frames:v", "1", pic},
		{"-f", "lavfi", "-i", "sine", "-t", "2", "-write_id3v1", "1", "-metadata", "title=Old", "-metadata", "comment=gone", src},
	} {
		if out, err := exec.Command("ffmpeg", append([]string{"-v", "error"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	hash := func(path string) string {
		out, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-map", "0:a", "-c", "copy", "-f", "md5", "-").Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	long := strings.Repeat("Größe ", 100) // needs more than 7 bits for its length
	tags := []Tag{{"TITLE", long}, {"ARTIST", "Jürgen"}, {"ALBUM", "Mine"}, {"TRACKNUMBER", "3"}, {"TRACKTOTAL", "12"}, {"DISCNUMBER", "1"},
		{"DATE", ""}, {"MUSICBRAINZ_ALBUMID", "r1"}, {"COMPOSER", "John Roe"}}
	dst, again := dir+"/b.mp3", dir+"/c.mp3"
	if err := MP3(src, dst, tags, pic); err != nil {
		t.Fatal(err)
	}
	info, err := Probe(t.Context(), dst)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"title": long, "artist": "Jürgen", "album": "Mine", "track": "3/12", "disc": "1", "composer": "John Roe",
		"musicbrainz album id": "r1", "comment": "", "date": ""} {
		if got := info.Tags[k]; got != want {
			t.Errorf("%s: %q", k, got)
		}
	}
	if b, err := Picture(t.Context(), dst); err != nil || !bytes.HasPrefix(b, []byte{0xff, 0xd8}) {
		t.Error("no picture", err)
	}
	if hash(src) != hash(dst) {
		t.Error("the sound has changed")
	}
	// With the same tags again, nothing changes at all.
	if err := MP3(dst, again, tags, pic); err != nil {
		t.Fatal(err)
	}
	if info, err := Probe(t.Context(), again); err != nil || info.Tags["title"] != long || hash(again) != hash(src) {
		t.Error(err)
	}
	if err := os.WriteFile(src, id3(tags, nil), 0o644); err != nil {
		t.Fatal(err)
	}
	if MP3(src, dst, tags, "") == nil {
		t.Error("no error without any sound")
	}
}
