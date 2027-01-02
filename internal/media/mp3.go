package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

// frames are the names in ID3 for those in FLAC. Without a fixed one, the names are
// those of MusicBrainz Picard.
var frames = map[string]string{
	"TITLE": "TIT2", "ARTIST": "TPE1", "ALBUM": "TALB", "ALBUMARTIST": "TPE2", "DATE": "TDRC", "GENRE": "TCON",
	"COMPOSER": "TCOM", "DISCSUBTITLE": "TSST", "ORIGINALYEAR": "TDOR",
	"MUSICBRAINZ_ALBUMID": "MusicBrainz Album Id", "MUSICBRAINZ_RELEASEGROUPID": "MusicBrainz Release Group Id",
	"MUSICBRAINZ_ALBUMARTISTID": "MusicBrainz Album Artist Id",
}

// MP3 copies src to dst with the given tags and cover instead of its own. The sound
// stays as it is, bit for bit.
func MP3(src, dst string, tags []Tag, cover string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	from, to, err := sound(in)
	if err != nil {
		return fmt.Errorf("%s: %w", src, err)
	}
	var picture []byte
	if cover != "" {
		if picture, err = os.ReadFile(cover); err != nil {
			return err
		}
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := out.Write(id3(tags, picture)); err != nil {
		return err
	}
	if _, err := io.Copy(out, io.NewSectionReader(in, from, to-from)); err != nil {
		return err
	}
	return out.Close()
}

// sound returns what is between the ID3 tags at the start and the one at the end.
func sound(f *os.File) (from, to int64, err error) {
	st, err := f.Stat()
	if err != nil {
		return 0, 0, err
	}
	to = st.Size()
	b := make([]byte, 128)
	for { // some files have several
		if n, err := f.ReadAt(b[:10], from); n < 10 && err != io.EOF {
			return 0, 0, err
		} else if n < 10 || string(b[:3]) != "ID3" || (b[6]|b[7]|b[8]|b[9])&0x80 != 0 {
			break
		}
		from += 10 + (int64(b[6])<<21 | int64(b[7])<<14 | int64(b[8])<<7 | int64(b[9]))
		if b[5]&0x10 != 0 { // a footer
			from += 10
		}
	}
	if to-from >= 128 {
		if _, err := f.ReadAt(b, to-128); err != nil {
			return 0, 0, err
		}
		if string(b[:3]) == "TAG" {
			to -= 128
		}
	}
	if from >= to {
		return 0, 0, fmt.Errorf("there is nothing but tags")
	}
	return from, to, nil
}

// id3 makes a tag according to https://id3.org/id3v2.4.0-structure.
func id3(tags []Tag, cover []byte) []byte {
	const utf8 = "\x03"
	var body bytes.Buffer
	frame := func(id, content string) {
		body.WriteString(id)
		body.Write(synchsafe(len(content)))
		body.Write([]byte{0, 0})
		body.WriteString(content)
	}
	value := map[string]string{}
	for _, t := range tags {
		v := strings.ReplaceAll(t.Value, "\x00", "")
		value[t.Name] = v
		if v == "" {
			continue
		}
		switch name := frames[t.Name]; {
		case len(name) == 4:
			frame(name, utf8+v)
		case name != "":
			frame("TXXX", utf8+name+"\x00"+v)
		case t.Name == "MUSICBRAINZ_TRACKID": // the recording
			frame("UFID", "http://musicbrainz.org\x00"+v)
		}
	}
	for id, names := range map[string][2]string{"TRCK": {"TRACKNUMBER", "TRACKTOTAL"}, "TPOS": {"DISCNUMBER", "DISCTOTAL"}} {
		n, total := value[names[0]], value[names[1]]
		if n != "" && total != "" {
			n += "/" + total
		}
		if n != "" {
			frame(id, utf8+n)
		}
	}
	if len(cover) > 0 {
		const front = "\x03"
		frame("APIC", utf8+http.DetectContentType(cover)+"\x00"+front+"\x00"+string(cover))
	}
	return append(append([]byte("ID3\x04\x00\x00"), synchsafe(body.Len())...), body.Bytes()...)
}

// synchsafe has 7 bits in each byte.
func synchsafe(n int) []byte {
	return binary.BigEndian.AppendUint32(nil, uint32(n&0x7f|(n>>7&0x7f)<<8|(n>>14&0x7f)<<16|(n>>21&0x7f)<<24))
}

// Picture returns the cover in a music file as JPEG, or nothing if it has none.
func Picture(ctx context.Context, path string) ([]byte, error) {
	info, err := Probe(ctx, path)
	if err != nil || info.count("video") == 0 {
		return nil, err
	}
	return run(ctx, "ffmpeg", "-v", "error", "-i", path, "-map", "0:v:0", "-frames:v", "1", "-c:v", "mjpeg", "-q:v", "2", "-f", "image2pipe", "-")
}
