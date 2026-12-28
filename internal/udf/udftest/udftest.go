// Package udftest has a disc image for tests. It is embedded, because the tests
// of the packages run without the source code.
package udftest

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"testing"
)

//go:embed dvd.iso.gz
var dvd []byte

// DVD returns the image of a small DVD with a UDF file system, made by mkisofs.
//
// It contains VIDEO_TS/VTS_01_1.VOB and VIDEO_TS/VTS_01_2.VOB with 50 blocks of
// 2048 bytes each. Every block starts with a line that names its file and its
// position there, counted from 0, e.g. "part 2 block 7". So a test can tell
// whether it found the right place in the image.
func DVD(t *testing.T) []byte {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(dvd))
	if err != nil {
		t.Fatal(err)
	}
	image, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return image
}
