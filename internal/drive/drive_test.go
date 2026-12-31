package drive

import (
	"encoding/hex"
	"strings"
	"testing"
	"unsafe"
)

func TestFirstLayer(t *testing.T) {
	var s dvdStruct
	// As in linux/cdrom.h
	if unsafe.Sizeof(s) != 2056 || unsafe.Offsetof(s.layers) != 6 || unsafe.Offsetof(s.start) != 12 || unsafe.Offsetof(s.endFirst) != 20 {
		t.Fatal("wrong layout")
	}
	const start, opposite, two = 0x30000, 1 << 4, 1 << 5
	for name, c := range map[string]struct {
		s        dvdStruct
		disc     int64 // sectors
		want     int64
		parallel bool
		fails    bool
	}{
		"one layer":       {s: dvdStruct{layers: 1, start: start, end: start + 999}, disc: 1000},
		"opposite":        {s: dvdStruct{layers: 1 | opposite | two, start: start, end: 0xFFFFFF, endFirst: start + 599}, disc: 1000, want: 600},
		"parallel":        {s: dvdStruct{layers: 1 | two, start: start, end: start + 299}, disc: 1000, want: 300, parallel: true},
		"nonsense":        {s: dvdStruct{layers: 1 | opposite | two, start: start}, disc: 1000, fails: true},
		"less than half":  {s: dvdStruct{layers: 1 | opposite | two, start: start, endFirst: start + 299}, disc: 1000, fails: true},
		"more than there": {s: dvdStruct{layers: 1 | opposite | two, start: start, endFirst: start + 1999}, disc: 1000, fails: true},
	} {
		got, parallel, err := c.s.firstLayer(c.disc * 2048)
		if got != c.want*2048 || parallel != c.parallel || (err != nil) != c.fails {
			t.Error(name, got, parallel, err)
		}
	}
}

func TestBlurayLayer(t *testing.T) {
	// What a drive (ASUS BW-16D1HT) told about a disc with 24132448 sectors
	const size = 24132448 * 2048
	b, err := hex.DecodeString("10020000" +
		"4449011000002000" + "42444f0121010300" + "0000000001ee3ddf" + "0010000000c8febe" + strings.Repeat("00", 28) + "007dfc00" +
		"4449011100012000" + "42444f0121010300" + "0000000001ee3ddf" + "0137014001effffe" + strings.Repeat("00", 28) + "007dfc00" +
		strings.Repeat("00", 128))
	if err != nil || len(b) != 4+4*informationUnit {
		t.Fatal(len(b), err)
	}
	if got, err := blurayLayer(b, size); got != 12123840*2048 || err != nil {
		t.Error(got, err)
	}
	if got, err := blurayLayer(b, size-2048); got != 0 || err == nil {
		t.Error("wrong size:", got, err)
	}
	one := append(b[:4+informationUnit:4+informationUnit], make([]byte, 3*informationUnit)...)
	if got, err := blurayLayer(one, size); got != 0 || err != nil {
		t.Error("one layer:", got, err)
	}
	if got, err := blurayLayer(make([]byte, len(b)), size); got != 0 || err == nil {
		t.Error("nothing:", got, err)
	}
}

func TestHeader(t *testing.T) {
	var h sgHeader
	if unsafe.Sizeof(h) != 88 || unsafe.Offsetof(h.data) != 16 || unsafe.Offsetof(h.timeout) != 40 || unsafe.Offsetof(h.status) != 64 || unsafe.Offsetof(h.hostStatus) != 68 {
		t.Error("wrong layout")
	}
}
