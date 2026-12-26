package media

import (
	"slices"
	"strings"
	"testing"
)

func TestAudio(t *testing.T) {
	track := func(i int, codec, profile string, channels int, lang, rate, title string) Stream {
		return Stream{Index: i + 1, Type: "audio", Codec: codec, Profile: profile, Channels: channels, BitRate: rate,
			Tags: map[string]string{"language": lang, "title": title}}
	}
	tracks := []Stream{
		track(0, "dts", "DTS-HD HRA", 8, "ger", "", "Surround 7.1"),
		track(1, "dts", "DTS", 6, "ger", "1536000", "Surround 5.1"), // the same
		track(2, "dts", "DTS-HD MA", 6, "eng", "", "a, b"),
		track(3, "dts", "DTS", 2, "eng", "1536000", ""), // a commentary
		track(4, "ac3", "", 6, "eng", "448000", ""),
		track(5, "pcm_s16le", "", 1, "eng", "768000", ""),
	}
	keep := withoutCores(tracks, func(hd, core int) bool { return hd == 0 && core == 1 })
	if !slices.Equal(keep, []int{0, 2, 3, 4, 5}) {
		t.Fatal(keep)
	}
	got := strings.Join(EncodeOptions{Audio: "eac3", Surround: 448, Stereo: 192}.audioArgs(tracks, keep), " ")
	for _, want := range []string{"--audio 1,3,4,5,6 ", "--aencoder eac3,eac3,eac3,copy,eac3 ", "--aname Surround 5.1,a; b,,, ",
		"--ab 448,448,192,0,96 ", "--mixdown 5point1,5point1,stereo,none,mono"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is not in %s", want, got)
		}
	}
	if got := strings.Join(EncodeOptions{Audio: "copy"}.audioArgs(tracks, keep), " "); !strings.Contains(got, "copy,copy,copy,copy,copy") || strings.Contains(got, "--ab") {
		t.Error(got)
	}
}
