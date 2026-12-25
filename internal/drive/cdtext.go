package drive

import (
	"bytes"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
	"golang.org/x/text/encoding/charmap"
)

const (
	cdromSendPacket = 0x5393
	dataRead        = 2 // CGC_DATA_READ
)

// packetCommand is struct cdrom_generic_command.
type packetCommand struct {
	cmd       [12]byte
	buffer    unsafe.Pointer
	buflen    uint32
	stat      int32
	sense     unsafe.Pointer
	direction uint8
	quiet     int32
	timeout   int32
	reserved  unsafe.Pointer
}

// ReadCDText returns the titles and artists stored on an audio CD. Track 0 is
// the album. Few discs have it, so there is no error, just empty maps.
func ReadCDText(dev string) (titles, artists map[int]string) {
	fd, err := open(dev)
	if err != nil {
		return nil, nil
	}
	defer unix.Close(fd)
	buf := make([]byte, 4+18*255*8)
	c := packetCommand{buffer: unsafe.Pointer(&buf[0]), buflen: uint32(len(buf)), direction: dataRead, quiet: 1, timeout: 20000}
	// READ TOC/PMA/ATIP, format 5
	c.cmd = [12]byte{0x43, 0, 5, 0, 0, 0, 0, byte(len(buf) >> 8), byte(len(buf))}
	_, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), cdromSendPacket, uintptr(unsafe.Pointer(&c)))
	runtime.KeepAlive(buf)
	if e != 0 {
		return nil, nil
	}
	n := 2 + int(buf[0])<<8 + int(buf[1])
	if n < 4 || n > len(buf) {
		return nil, nil
	}
	return parseCDText(buf[4:n])
}

// parseCDText decodes packs of 18 bytes: type, track, sequence, block and
// position, 12 bytes of text, checksum. Texts end with a zero byte and run on
// from pack to pack and from track to track.
func parseCDText(data []byte) (titles, artists map[int]string) {
	type stream struct {
		track int
		text  []byte
		out   map[int]string
	}
	streams := map[byte]*stream{0x80: {out: map[int]string{}}, 0x81: {out: map[int]string{}}}
	for ; len(data) >= 18; data = data[18:] {
		s := streams[data[0]]
		doubleByte, block := data[3]&0x80 != 0, data[3]>>4&7
		if s == nil || doubleByte || block != 0 { // only the first language
			continue
		}
		if len(s.text) == 0 {
			s.track = int(data[1] & 0x7f)
		}
		for _, b := range data[4:16] {
			if b != 0 {
				s.text = append(s.text, b)
				continue
			}
			if len(s.text) > 0 {
				text := decodeLatin(s.text)
				if text == "\t" { // same as the track before
					text = s.out[s.track-1]
				}
				if text = strings.TrimSpace(text); text != "" {
					s.out[s.track] = text
				}
			}
			s.track++
			s.text = nil
		}
	}
	return streams[0x80].out, streams[0x81].out
}

func decodeLatin(b []byte) string {
	out, err := charmap.ISO8859_1.NewDecoder().Bytes(bytes.Clone(b))
	if err != nil {
		return ""
	}
	return string(out)
}
