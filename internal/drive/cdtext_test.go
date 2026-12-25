package drive

import "testing"

func TestParseCDText(t *testing.T) {
	pack := func(kind, track byte, text string) []byte {
		p := make([]byte, 18)
		p[0], p[1] = kind, track
		copy(p[4:16], text)
		return p
	}
	var data []byte
	data = append(data, pack(0x80, 0, "Hunger's Tee")...)
	data = append(data, pack(0x80, 0, "th\x00Well\x00Shad")...)
	data = append(data, pack(0x80, 2, "ow\x00M\xfcde\x00\x00\x00\x00\x00")...)
	data = append(data, pack(0x81, 0, "5uu's\x00\t\x00\t\x00G\x00")...)
	titles, artists := parseCDText(data)
	if titles[0] != "Hunger's Teeth" || titles[1] != "Well" || titles[2] != "Shadow" || titles[3] != "Müde" || len(titles) != 4 {
		t.Errorf("%v", titles)
	}
	if artists[0] != "5uu's" || artists[1] != "5uu's" || artists[3] != "G" {
		t.Errorf("%v", artists)
	}
}
