// Package udf finds out where on a DVD or Blu-ray disc a file is.
//
// It only knows what these need: UDF 1.02, and 2.50 with a metadata partition.
// The layout is in ECMA-167 and in the UDF specification of OSTA.
package udf

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
)

const (
	block  = 2048
	anchor = 256
	// A disc could be damaged, so nothing on it is believed without a limit.
	maxExtents = 100000
	maxDir     = 8 << 20
)

// Tags of the descriptors
const (
	tagAnchor        = 2
	tagPartition     = 5
	tagLogicalVolume = 6
	tagTerminator    = 8
	tagFileSet       = 256
	tagFileID        = 257
	tagAllocation    = 258
	tagFile          = 261
	tagExtendedFile  = 266
)

type extent struct {
	partition int // index of FS.partitions
	pos       int64
	bytes     int64
}

type partition struct {
	start int64 // block
	meta  []extent
}

type address struct {
	partition int
	block     int64
}

type FS struct {
	r          io.ReaderAt
	partitions []partition
	root       address
}

func u16(b []byte, i int) int   { return int(binary.LittleEndian.Uint16(b[i:])) }
func u32(b []byte, i int) int64 { return int64(binary.LittleEndian.Uint32(b[i:])) }

func (f *FS) read(n int64) ([]byte, error) {
	b := make([]byte, block)
	if _, err := f.r.ReadAt(b, n*block); err != nil {
		return nil, err
	}
	return b, nil
}

// Open reads the descriptors of the volume.
func Open(r io.ReaderAt) (*FS, error) {
	f := &FS{r: r}
	b, err := f.read(anchor)
	if err != nil {
		return nil, err
	}
	if u16(b, 0) != tagAnchor {
		return nil, errors.New("no UDF file system")
	}
	starts := map[int]int64{} // of the partitions, by number
	var volume []byte
	first, count := u32(b, 20), u32(b, 16)/block
	for n := first; n < first+min(count, 64); n++ {
		if b, err = f.read(n); err != nil {
			return nil, err
		}
		switch u16(b, 0) {
		case tagPartition:
			starts[u16(b, 22)] = u32(b, 188)
		case tagLogicalVolume:
			volume = b
		}
		if u16(b, 0) == tagTerminator {
			break
		}
	}
	if volume == nil || u32(volume, 212) != block {
		return nil, errors.New("no usable UDF volume")
	}
	maps := volume[440:]
	for range min(u32(volume, 268), 8) {
		if len(maps) < 2 || int(maps[1]) < 6 || int(maps[1]) > len(maps) {
			return nil, errors.New("bad UDF partition map")
		}
		m := maps[:maps[1]]
		maps = maps[len(m):]
		switch {
		case m[0] == 1:
			f.partitions = append(f.partitions, partition{start: starts[u16(m, 4)]})
		case m[0] == 2 && len(m) >= 64 && strings.HasPrefix(string(m[5:28]), "*UDF Metadata Partition"):
			// The metadata is in a file of the real partition.
			f.partitions = append(f.partitions, partition{start: starts[u16(m, 38)]})
			i := len(f.partitions) - 1
			_, extents, _, err := f.entry(address{i, u32(m, 40)})
			if err != nil {
				return nil, fmt.Errorf("UDF metadata: %w", err)
			}
			f.partitions[i].meta = extents
		default:
			return nil, errors.New("unknown kind of UDF partition")
		}
	}
	b, err = f.descriptor(address{u16(volume, 256), u32(volume, 252)}, tagFileSet)
	if err != nil {
		return nil, err
	}
	f.root = address{u16(b, 408), u32(b, 404)}
	return f, nil
}

// absolute returns the number of the block on the disc.
func (f *FS) absolute(a address) (int64, error) {
	if a.partition < 0 || a.partition >= len(f.partitions) {
		return 0, errors.New("bad UDF partition")
	}
	p := f.partitions[a.partition]
	if p.meta == nil {
		return p.start + a.block, nil
	}
	n := a.block
	for _, x := range p.meta {
		if blocks := (x.bytes + block - 1) / block; n >= blocks {
			n -= blocks
			continue
		}
		return p.start + x.pos + n, nil
	}
	return 0, errors.New("bad UDF metadata address")
}

func (f *FS) descriptor(a address, tags ...int) ([]byte, error) {
	n, err := f.absolute(a)
	if err != nil {
		return nil, err
	}
	b, err := f.read(n)
	if err != nil {
		return nil, err
	}
	for _, t := range tags {
		if u16(b, 0) == t {
			return b, nil
		}
	}
	return nil, fmt.Errorf("unexpected UDF descriptor %d", u16(b, 0))
}

// entry reads a file entry: its size and where the content is, or the content
// itself if that is in the entry.
func (f *FS) entry(a address) (size int64, extents []extent, content []byte, err error) {
	b, err := f.descriptor(a, tagFile, tagExtendedFile)
	if err != nil {
		return 0, nil, nil, err
	}
	header := 176
	if u16(b, 0) == tagExtendedFile {
		header = 216
	}
	size = int64(binary.LittleEndian.Uint64(b[56:]))
	from := int64(header) + u32(b, header-8)
	to := from + u32(b, header-4)
	if to > block {
		return 0, nil, nil, errors.New("bad UDF file entry")
	}
	kind, list := u16(b, 34)&7, b[from:to]
	if kind == 3 {
		return size, nil, list, nil
	}
	step := map[int]int{0: 8, 1: 16}[kind]
	if step == 0 {
		return 0, nil, nil, errors.New("unknown kind of UDF allocation")
	}
	for len(list) >= step && len(extents) < maxExtents {
		x := extent{partition: a.partition, bytes: u32(list, 0) & (1<<30 - 1), pos: u32(list, 4)}
		if kind == 1 {
			x.partition = u16(list, 8)
		}
		what := u32(list, 0) >> 30
		list = list[step:]
		if x.bytes == 0 {
			break
		}
		if what == 3 { // the list goes on elsewhere
			b, err := f.descriptor(address{x.partition, x.pos}, tagAllocation)
			if err != nil {
				return 0, nil, nil, err
			}
			list = b[24:min(block, 24+u32(b, 20))]
			extents = append(extents, extent{}) // counts, in case it goes in circles
			continue
		}
		extents = append(extents, x)
	}
	return size, extents, nil, nil
}

func (f *FS) content(a address) ([]byte, error) {
	size, extents, content, err := f.entry(a)
	if err != nil || content != nil {
		return content, err
	}
	if size > maxDir {
		return nil, errors.New("UDF directory is too big")
	}
	for _, x := range extents {
		for i := int64(0); i*block < x.bytes; i++ {
			n, err := f.absolute(address{x.partition, x.pos + i})
			if err != nil {
				return nil, err
			}
			b, err := f.read(n)
			if err != nil {
				return nil, err
			}
			content = append(content, b[:min(block, x.bytes-i*block)]...)
			if int64(len(content)) >= size {
				return content[:size], nil
			}
		}
	}
	return content, nil
}

// find looks for a name in a directory, regardless of upper and lower case.
func (f *FS) find(dir address, name string) (address, error) {
	b, err := f.content(dir)
	if err != nil {
		return address{}, err
	}
	for len(b) >= 38 && u16(b, 0) == tagFileID {
		start := 38 + u16(b, 36)
		end := start + int(b[19])
		if end > len(b) {
			break
		}
		const deleted, parent = 4, 8
		if b[18]&(deleted|parent) == 0 && strings.EqualFold(text(b[start:end]), name) {
			return address{u16(b, 28), u32(b, 24)}, nil
		}
		b = b[min(len(b), (end+3)&^3):]
	}
	return address{}, fmt.Errorf("%s not found", name)
}

func text(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	var u []uint16
	if b[0] == 16 {
		for i := 1; i+1 < len(b); i += 2 {
			u = append(u, binary.BigEndian.Uint16(b[i:]))
		}
	} else {
		for _, c := range b[1:] {
			u = append(u, uint16(c))
		}
	}
	return string(utf16.Decode(u))
}

// Locate returns the position on the disc, in bytes, of an offset in a file.
func (f *FS) Locate(path string, offset int64) (int64, error) {
	a := f.root
	for name := range strings.SplitSeq(strings.Trim(path, "/"), "/") {
		var err error
		if a, err = f.find(a, name); err != nil {
			return 0, err
		}
	}
	_, extents, _, err := f.entry(a)
	if err != nil {
		return 0, err
	}
	for i, x := range extents {
		// The parts of a video on a DVD follow each other, and the offset may be
		// that in all of them together. So it can be behind the end.
		if offset < x.bytes || i == len(extents)-1 {
			n, err := f.absolute(address{x.partition, x.pos})
			return n*block + offset, err
		}
		offset -= x.bytes
	}
	return 0, fmt.Errorf("%s has no content", path)
}
