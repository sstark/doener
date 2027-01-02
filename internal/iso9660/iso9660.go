// Package iso9660 lists the files on a data disc and tells where they are.
//
// It knows plain ISO 9660 (ECMA-119), where names may be shortened and in capitals,
// and Joliet and Rock Ridge (IEEE P1282), which have the full ones.
package iso9660

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
)

const (
	// Block is the size of a sector.
	Block = 2048
	first = 16 // block of the first volume descriptor, in the session

	// Type of a volume descriptor
	primary       = 1
	supplementary = 2
	terminator    = 255

	// Flags of a directory record
	directory  = 2
	associated = 4 // e.g. the resource fork of a file from a Mac

	// A broken disc must not keep us busy for long.
	maxDescriptors = 32
	maxDirs        = 5000
	maxDirSize     = 4 << 20
)

// File is a file or directory. Its content is in one piece.
type File struct {
	Path  string // with a leading slash
	Dir   bool
	Start int64 // in bytes
	Size  int64
}

// Walk calls visit for the files and directories of a session, which begins at the
// given block, until it returns false. Everything in a directory comes before what is
// in its subdirectories. It returns the label of the disc.
func Walk(r io.ReaderAt, session int64, visit func(File) bool) (label string, err error) {
	label, root, joliet, err := volume(r, session)
	if err != nil {
		return "", err
	}
	seen := map[int64]bool{root.Start: true}
	for todo := []File{root}; len(todo) > 0; todo = todo[1:] {
		d := todo[0]
		if d.Size > maxDirSize {
			return label, fmt.Errorf("directory %q has %d bytes", d.Path, d.Size)
		}
		b := make([]byte, d.Size)
		if _, err := r.ReadAt(b, d.Start); err != nil {
			return label, fmt.Errorf("read directory %q: %w", d.Path, err)
		}
		for i := 0; i < len(b); {
			n := int(b[i])
			if n == 0 { // no record crosses the end of a block
				i = (i/Block + 1) * Block
				continue
			}
			if n < 34 || i+n > len(b) || 33+int(b[i+32]) > n {
				return label, fmt.Errorf("directory %q is damaged", d.Path)
			}
			rec := b[i : i+n]
			i += n
			name, flags := string(rec[33:33+int(rec[32])]), rec[25]
			if name == "\x00" || name == "\x01" || flags&associated != 0 { // itself and its parent
				continue
			}
			if joliet {
				name = decode(name)
			}
			if long := rockRidge(r, rec); long != "" && !joliet {
				name = long
			} else {
				name, _, _ = strings.Cut(name, ";") // the version
			}
			name = strings.ReplaceAll(name, "/", "_")
			f := entry(d.Path+"/"+name, rec)
			if !visit(f) {
				return label, nil
			}
			if f.Dir && !seen[f.Start] {
				if len(seen) == maxDirs {
					return label, errors.New("too many directories")
				}
				seen[f.Start] = true
				todo = append(todo, f)
			}
		}
	}
	return label, nil
}

// entry interprets a directory record. The attributes come before the content.
func entry(path string, rec []byte) File {
	return File{path, rec[25]&directory != 0, (int64(binary.LittleEndian.Uint32(rec[2:])) + int64(rec[1])) * Block,
		int64(binary.LittleEndian.Uint32(rec[10:]))}
}

// rockRidge returns the full name of a file, or "" if there is none.
func rockRidge(r io.ReaderAt, rec []byte) (name string) {
	b := rec[min(len(rec), (33+int(rec[32])+1)/2*2):]
	for range 8 { // areas that hold the fields
		var more []byte
		for len(b) >= 5 && int(b[2]) >= 5 && int(b[2]) <= len(b) {
			f := b[:b[2]]
			b = b[b[2]:]
			switch string(f[:2]) {
			case "NM":
				name += string(f[5:])
			case "CE": // the rest is somewhere else
				if len(f) < 28 {
					continue
				}
				more = make([]byte, min(Block, binary.LittleEndian.Uint32(f[20:])))
				at := int64(binary.LittleEndian.Uint32(f[4:]))*Block + int64(binary.LittleEndian.Uint32(f[12:]))
				if _, err := r.ReadAt(more, at); err != nil {
					more = nil
				}
			}
		}
		if more == nil {
			break
		}
		b = more
	}
	return name
}

func decode(s string) string {
	u := make([]uint16, len(s)/2)
	for i := range u {
		u[i] = uint16(s[2*i])<<8 | uint16(s[2*i+1])
	}
	return string(utf16.Decode(u))
}

// volume returns the root directory, of Joliet if there is one.
func volume(r io.ReaderAt, session int64) (label string, root File, joliet bool, err error) {
	found := false
	b := make([]byte, Block)
	for n := session + first; n < session+first+maxDescriptors; n++ {
		if _, err := r.ReadAt(b, n*Block); err != nil {
			if found {
				break
			}
			return "", File{}, false, fmt.Errorf("read volume descriptor: %w", err)
		}
		if string(b[1:6]) != "CD001" || b[0] == terminator {
			break
		}
		switch escape := string(b[88:91]); {
		case b[0] == primary && !found:
			found = true
			label, root = strings.Trim(string(b[40:72]), " \x00"), entry("", b[156:190])
		case b[0] == supplementary && (escape == "%/@" || escape == "%/C" || escape == "%/E"):
			if long := strings.Trim(decode(string(b[40:72])), " \x00"); label == "" {
				label = long
			}
			return label, entry("", b[156:190]), true, nil
		}
	}
	if !found {
		return "", File{}, false, errors.New("no ISO 9660 file system")
	}
	return label, root, false, nil
}
