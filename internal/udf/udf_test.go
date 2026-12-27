package udf

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"testing"
)

// The image is from mkisofs -udf. Its blocks contain what they are.
func TestDVD(t *testing.T) {
	z, err := os.Open("testdata/dvd.iso.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	r, err := gzip.NewReader(z)
	if err != nil {
		t.Fatal(err)
	}
	image, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	f, err := Open(bytes.NewReader(image))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path  string
		block int64
		want  string
	}{
		{"/VIDEO_TS/VTS_01_1.VOB", 0, "part 1 block 0\n"},
		{"/VIDEO_TS/VTS_01_1.VOB", 49, "part 1 block 49\n"},
		{"/video_ts/vts_01_2.vob", 7, "part 2 block 7\n"},
		{"/VIDEO_TS/VTS_01_1.VOB", 53, "part 2 block 3\n"}, // offset in all parts
	} {
		pos, err := f.Locate(c.path, c.block*block)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(image[pos:], []byte(c.want)) {
			t.Errorf("%s %d: %q", c.path, c.block, image[pos:pos+20])
		}
	}
	if _, err := f.Locate("/VIDEO_TS/OTHER.VOB", 0); err == nil {
		t.Error("found a file that isn't there")
	}
}

// bluray builds an image like that of a Blu-ray disc: UDF 2.50 with a metadata
// partition in two pieces, and a video in two pieces.
func bluray() []byte {
	const (
		start = 300 // of the partition
		meta  = 10  // file entry of the metadata, in the partition
	)
	image := make([]byte, 1000*block)
	at := func(n int) []byte { return image[n*block : (n+1)*block] }
	p16 := func(b []byte, i, v int) { binary.LittleEndian.PutUint16(b[i:], uint16(v)) }
	p32 := func(b []byte, i, v int) { binary.LittleEndian.PutUint32(b[i:], uint32(v)) }
	// blocks of the metadata partition: 0-3 are at 20, 4-7 at 40
	inMeta := func(n int) []byte {
		if n < 4 {
			return at(start + 20 + n)
		}
		return at(start + 40 + n - 4)
	}
	b := at(anchor)
	p16(b, 0, tagAnchor)
	p32(b, 16, 16*block)
	p32(b, 20, 32)
	b = at(32)
	p16(b, 0, tagPartition)
	p16(b, 22, 0)
	p32(b, 188, start)
	b = at(33)
	p16(b, 0, tagLogicalVolume)
	p32(b, 212, block)
	p32(b, 252, 0) // file set: block 0 of partition 1
	p16(b, 256, 1)
	p32(b, 264, 6+64)
	p32(b, 268, 2)
	m := b[440:]
	m[0], m[1] = 1, 6
	m = m[6:]
	m[0], m[1] = 2, 64
	copy(m[5:], "*UDF Metadata Partition")
	p32(m, 40, meta)
	p16(at(34), 0, tagTerminator)

	entry := func(b []byte, size, kind int, list ...int) {
		p16(b, 0, tagExtendedFile)
		p16(b, 34, kind)
		p32(b, 56, size)
		for i, v := range list {
			p32(b, 216+4*i, v)
		}
		p32(b, 212, 4*len(list))
	}
	entry(at(start+meta), 8*block, 0, 4*block, 20, 4*block, 40)
	b = inMeta(0)
	p16(b, 0, tagFileSet)
	p32(b, 404, 1)
	p16(b, 408, 1)
	dir := func(b []byte, name string, icb int) {
		p16(b, 0, tagFileID)
		b[18] = 8 // first the parent
		b = b[40:]
		p16(b, 0, tagFileID)
		b[19] = byte(1 + len(name))
		p32(b, 24, icb)
		p16(b, 28, 1)
		b[38] = 8
		copy(b[39:], name)
	}
	entry(inMeta(1), 100, 0, 100, 2) // directory in a block
	dir(inMeta(2), "BDMV", 5)
	entry(inMeta(5), 100, 3) // directory in the entry itself
	p32(inMeta(5), 212, 100)
	dir(inMeta(5)[216:], "00003.m2ts", 6)
	entry(inMeta(6), 30*block, 1, 10*block, 100, 0, 0, 20*block, 200, 0, 0)
	for i := range 10 {
		copy(at(start+100+i), fmt.Sprintf("block %d\n", i))
	}
	for i := range 20 {
		copy(at(start+200+i), fmt.Sprintf("block %d\n", 10+i))
	}
	return image
}

func TestBluray(t *testing.T) {
	image := bluray()
	f, err := Open(bytes.NewReader(image))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int64{0, 9, 10, 29} {
		pos, err := f.Locate("/BDMV/00003.m2ts", n*block)
		if err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf("block %d\n", n); !bytes.HasPrefix(image[pos:], []byte(want)) {
			t.Errorf("%d: %q", n, image[pos:pos+20])
		}
	}
}

// Whatever is on a damaged disc, it must neither crash nor hang.
func FuzzOpen(f *testing.F) {
	image := bluray()
	f.Add(uint32(33*block+440), []byte{2, 64})
	f.Fuzz(func(t *testing.T, at uint32, b []byte) {
		broken := bytes.Clone(image)
		copy(broken[int(at)%len(broken):], b)
		if fs, err := Open(bytes.NewReader(broken)); err == nil {
			_, _ = fs.Locate("/BDMV/00003.m2ts", 5*block)
		}
	})
}
