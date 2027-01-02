// Package isotest makes images of data discs for tests.
package isotest

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"io"
	"path"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

const block = 2048

// File is a file on the disc. The path starts with a slash.
type File struct {
	Path string
	Data []byte
}

// Image returns a disc with these files. With joliet, only the Joliet part has them.
func Image(label string, joliet bool, files ...File) []byte {
	children := map[string][]string{"/": nil}
	content := map[string][]byte{}
	var add func(p string)
	add = func(p string) {
		parent := path.Dir(p)
		if p != "/" && !slices.Contains(children[parent], p) {
			add(parent)
			children[parent] = append(children[parent], p)
		}
	}
	for _, f := range files {
		add(f.Path)
		content[f.Path] = f.Data
	}
	var dirs []string
	for d := range children {
		if _, isFile := content[d]; !isFile {
			dirs = append(dirs, d)
		}
	}
	slices.Sort(dirs)
	encode := func(s string) string { return s }
	if joliet {
		encode = func(s string) string {
			var b []byte
			for _, u := range utf16.Encode([]rune(s)) {
				b = append(b, byte(u>>8), byte(u))
			}
			return string(b)
		}
	}

	start := map[string]int{}
	// The size of a directory doesn't depend on the positions, so the second
	// round has them right.
	for range 2 {
		next := 20
		for _, d := range dirs {
			b := slices.Concat(record("\x00", 0, 0, true), record("\x01", 0, 0, true))
			for _, c := range children[d] {
				isDir := slices.Contains(dirs, c)
				name := path.Base(c)
				if !isDir {
					name += ";1"
				}
				r := record(encode(name), start[c], len(content[c]), isDir)
				if len(b)%block+len(r) > block {
					b = pad(b)
				}
				b = append(b, r...)
			}
			content[d], start[d] = pad(b), next
			next += len(content[d]) / block
		}
		for _, f := range files {
			start[f.Path] = next
			next += len(pad(f.Data)) / block
		}
	}

	volume := func(kind, label, escape, root string) []byte {
		b := make([]byte, block)
		copy(b, kind+"CD001\x01")
		copy(b[40:72], label)
		copy(b[88:], escape)
		copy(b[156:], record("\x00", start[root], len(content[root]), true))
		return b
	}
	image := make([]byte, 16*block)
	empty := pad(slices.Concat(record("\x00", 0, 0, true), record("\x01", 0, 0, true)))
	if joliet {
		start["empty"], content["empty"] = 19, empty
		image = slices.Concat(image, volume("\x01", label+strings.Repeat(" ", 32-len(label)), "", "empty"),
			volume("\x02", encode(label), "%/E", "/"), pad([]byte("\xffCD001\x01")), empty)
	} else {
		image = slices.Concat(image, volume("\x01", label+strings.Repeat(" ", 32-len(label)), "", "/"),
			pad([]byte("\xffCD001\x01")), empty, empty)
	}
	for _, d := range dirs {
		image = append(image, content[d]...)
	}
	for _, f := range files {
		image = append(image, pad(f.Data)...)
	}
	return image
}

//go:embed rockridge.iso.gz
var rockRidge []byte

// RockRidge returns an image with long names that was made with "mkisofs -R".
func RockRidge(t *testing.T) []byte {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(rockRidge))
	if err != nil {
		t.Fatal(err)
	}
	image, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return image
}

func pad(b []byte) []byte {
	return slices.Concat(b, make([]byte, (block-len(b)%block)%block))
}

func record(name string, start, size int, isDir bool) []byte {
	b := make([]byte, (33+len(name)+1)/2*2)
	b[0] = byte(len(b))
	binary.LittleEndian.PutUint32(b[2:], uint32(start))
	binary.LittleEndian.PutUint32(b[10:], uint32(size))
	if isDir {
		b[25] = 2
	}
	b[32] = byte(len(name))
	copy(b[33:], name)
	return b
}
