package iso9660

import (
	"bytes"
	"fmt"
	"slices"
	"testing"

	"github.com/sstark/doener/internal/iso9660/isotest"
	"github.com/sstark/doener/internal/udf/udftest"
)

func list(t *testing.T, image []byte, session int64) (label string, files []File) {
	t.Helper()
	label, err := Walk(bytes.NewReader(image), session, func(f File) bool {
		files = append(files, f)
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	return label, files
}

func paths(files []File) (out []string) {
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

func TestWalk(t *testing.T) {
	for _, joliet := range []bool{false, true} {
		name := "TWO.MP3"
		if joliet {
			name = "Zwei – größer.mp3"
		}
		image := isotest.Image("MIX", joliet, isotest.File{Path: "/A/B/ONE.MP3", Data: []byte("one")}, isotest.File{Path: "/" + name, Data: []byte("two")})
		label, files := list(t, image, 0)
		if want := []string{"/A", "/" + name, "/A/B", "/A/B/ONE.MP3"}; label != "MIX" || !slices.Equal(paths(files), want) {
			t.Fatalf("%q %q", label, paths(files))
		}
		if f := files[3]; f.Dir || string(image[f.Start:f.Start+f.Size]) != "one" {
			t.Error(f)
		}
		if f := files[1]; string(image[f.Start:f.Start+f.Size]) != "two" {
			t.Error(f)
		}
	}
}

// A later session has its own descriptors, but counts blocks from the start of the disc.
func TestSession(t *testing.T) {
	image := isotest.Image("OLD", false, isotest.File{Path: "/ONE.MP3"})
	later := isotest.Image("NEW", false, isotest.File{Path: "/ONE.MP3"}, isotest.File{Path: "/TWO.MP3"})
	at := int64(len(later)) / Block
	both := slices.Concat(later, later) // so that the blocks are at the same place in the first part
	copy(both, image[:18*Block])
	if label, files := list(t, both, at); label != "NEW" || len(files) != 2 {
		t.Error(label, files)
	}
}

// A directory with more than one block
func TestManyFiles(t *testing.T) {
	var files []isotest.File
	var want []string
	for i := range 300 {
		want = append(want, fmt.Sprintf("/TRACK%03d.MP3", i))
		files = append(files, isotest.File{Path: want[i]})
	}
	if _, got := list(t, isotest.Image("MANY", false, files...), 0); !slices.Equal(paths(got), want) {
		t.Errorf("%q", paths(got))
	}
}

// An image that was made by mkisofs
func TestDVD(t *testing.T) {
	image := udftest.DVD(t)
	_, files := list(t, image, 0)
	i := slices.IndexFunc(files, func(f File) bool { return f.Path == "/VIDEO_TS/VTS_01_2.VOB" })
	if i < 0 || !bytes.HasPrefix(image[files[i].Start:], []byte("part 2 block 0")) || files[i].Size != 50*Block {
		t.Error(files)
	}
}

// Whatever is on a damaged disc, it must neither crash nor hang.
func FuzzWalk(f *testing.F) {
	image := isotest.Image("MIX", true, isotest.File{Path: "/A/B/ONE.MP3"}, isotest.File{Path: "/TWO.MP3"})
	f.Add(uint32(20*Block+70), []byte{255, 255})
	f.Fuzz(func(t *testing.T, at uint32, b []byte) {
		broken := bytes.Clone(image)
		copy(broken[int(at)%len(broken):], b)
		_, _ = Walk(bytes.NewReader(broken), 0, func(File) bool { return true })
	})
}
