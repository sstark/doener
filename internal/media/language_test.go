package media

import (
	"context"
	"os/exec"
	"testing"
)

func TestLanguage(t *testing.T) {
	for in, want := range map[string]string{"ger": "de", "deu": "de", "de-DE": "de", "eng": "en", "cze": "cs", "fil": "fil", "und": "", "": "", "??": "", "zxx": ""} {
		if got := Language(in); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
	if LanguageName("de") != "German" {
		t.Error(LanguageName("de"))
	}
}

func TestKeepAudio(t *testing.T) {
	dir := t.TempDir()
	args := []string{"-v", "error", "-f", "lavfi", "-i", "color=s=64x36:r=25", "-f", "lavfi", "-i", "sine", "-t", "2", "-map", "0"}
	for range 4 {
		args = append(args, "-map", "1")
	}
	for i, l := range []string{"eng", "ger", "jpn", "und"} {
		args = append(args, "-metadata:s:a:"+string(rune('0'+i)), "language="+l)
	}
	if out, err := exec.Command("ffmpeg", append(args, "-disposition:a:0", "default", dir+"/in.mkv")...).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	ctx := context.Background()
	if err := KeepAudio(ctx, dir+"/in.mkv", dir+"/out.mkv", []string{"de"}); err != nil {
		t.Fatal(err)
	}
	info, err := Probe(ctx, dir+"/out.mkv")
	if err != nil {
		t.Fatal(err)
	}
	a := info.Audio()
	if len(a) != 2 || a[0].Language != "de" || a[1].Language != "" {
		t.Errorf("%+v", a)
	}
	if err := KeepAudio(ctx, dir+"/in.mkv", dir+"/out.mkv", []string{"fr"}); err != nil {
		t.Fatal(err) // the undefined one is left
	}
}
