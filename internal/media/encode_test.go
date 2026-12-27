package media

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The versions of HandBrake differ in what they keep on their own.
func TestEncode(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"sub.srt": "1\n00:00:01,000 --> 00:00:03,000\nHello\n",
		"meta":    ";FFMETADATA1\ntitle=Brazil\n[CHAPTER]\nTIMEBASE=1/1\nSTART=0\nEND=10\ntitle=Start\n[CHAPTER]\nTIMEBASE=1/1\nSTART=10\nEND=20\ntitle=The end\n",
	} {
		if err := os.WriteFile(dir+"/"+name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=s=720x480:r=25", "-f", "lavfi", "-i", "sine=r=48000",
		"-i", dir+"/sub.srt", "-i", dir+"/meta", "-t", "20", "-map", "0", "-map", "1", "-map", "1", "-map", "2", "-map", "2",
		"-map_metadata", "3", "-map_chapters", "3", "-c:v", "mpeg2video", "-c:a", "ac3", "-ac", "2", "-c:s", "srt",
		"-metadata:s:a:0", "language=eng", "-metadata:s:a:0", "title=Stereo", "-metadata:s:a:1", "language=ger", "-metadata:s:a:1", "title=Kommentar",
		"-metadata:s:s:0", "language=eng", "-metadata:s:s:0", "title=Full", "-metadata:s:s:1", "language=ger", "-metadata:s:s:1", "title=SDH, for the deaf",
		dir+"/in.mkv").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, audio := range []string{"copy", "eac3"} {
		out := dir + "/" + audio + ".mkv"
		if err := Encode(t.Context(), dir+"/in.mkv", out, EncodeOptions{Command: "HandBrakeCLI", Encoder: "x265_10bit", Preset: "ultrafast", Profile: "auto",
			SD: 30, HD: 30, UHD: 30, Deinterlace: true, Audio: audio, Surround: 448, Stereo: 96}, func(float64) {}); err != nil {
			t.Fatal(err)
		}
		info, err := Probe(t.Context(), out)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, s := range info.Streams {
			if s.Type != "video" {
				got = append(got, s.Type+" "+Language(s.Tags["language"])+" "+s.Tags["title"])
			}
		}
		if s := strings.Join(got, "\n"); s != "audio en Stereo\naudio de Kommentar\nsubtitle en Full\nsubtitle de SDH, for the deaf" {
			t.Errorf("%s:\n%s", audio, s)
		}
		tags, _ := exec.Command("ffprobe", "-v", "error", "-show_entries", "format_tags=title:chapter_tags=title", "-of", "csv=p=0", out).Output()
		if s := strings.Join(strings.Fields(string(tags)), " "); s != "Start The end Brazil" {
			t.Errorf("%s: %s", audio, s)
		}
	}
}
