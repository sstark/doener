// Package drive talks to optical drives through the Linux cdrom ioctls.
package drive

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Values from linux/cdrom.h
const (
	cdromReadTOCHdr   = 0x5305
	cdromReadTOCEntry = 0x5306
	cdromMultisession = 0x5310
	cdromDriveStatus  = 0x5326
	cdromDiscStatus   = 0x5327
	dvdReadStruct     = 0x5390

	cdslCurrent = 0x7fffffff
	cdsDiscOK   = 4
	cdsAudio    = 100
	cdsMixed    = 105

	lbaFormat = 1
	leadout   = 0xAA
	dataTrack = 4
)

type Media int

const (
	None  Media = iota // empty, open or still spinning up
	Audio              // CD with audio tracks
	Data               // everything else: DVD, Blu-ray, data CD
)

func open(dev string) (int, error) {
	fd, err := unix.Open(dev, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("open %s: %w", dev, err)
	}
	return fd, nil
}

func ioctl(fd int, req, arg uintptr) (int, error) {
	r, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), req, arg)
	if e != 0 {
		return 0, e
	}
	return int(r), nil
}

// Detect lists the optical drives.
func Detect() []string {
	p, _ := filepath.Glob("/dev/sr[0-9]*")
	return p
}

// Status reports what is in the drive.
func Status(dev string) (Media, error) {
	fd, err := open(dev)
	if err != nil {
		return None, err
	}
	defer unix.Close(fd)
	st, err := ioctl(fd, cdromDriveStatus, cdslCurrent)
	if err != nil {
		return None, fmt.Errorf("%s: drive status: %w", dev, err)
	}
	if st != cdsDiscOK {
		return None, nil
	}
	st, err = ioctl(fd, cdromDiscStatus, 0)
	if err != nil {
		return None, fmt.Errorf("%s: disc status: %w", dev, err)
	}
	if st == cdsAudio || st == cdsMixed {
		return Audio, nil
	}
	return Data, nil
}

// Track is one entry of the table of contents.
type Track struct {
	Number int  `json:"number"`
	LBA    int  `json:"lba"`
	Data   bool `json:"data,omitempty"`
}

type tocEntry struct {
	track    uint8
	adrCtrl  uint8
	format   uint8
	_        uint8
	lba      int32
	datamode uint8
	_        [3]uint8
}

// ReadTOC returns the tracks and the start of the lead-out.
func ReadTOC(dev string) (tracks []Track, leadoutLBA int, err error) {
	fd, err := open(dev)
	if err != nil {
		return nil, 0, err
	}
	defer unix.Close(fd)
	var hdr [2]uint8
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), cdromReadTOCHdr, uintptr(unsafe.Pointer(&hdr))); e != 0 {
		return nil, 0, fmt.Errorf("%s: read TOC: %w", dev, e)
	}
	entry := func(n uint8) (tocEntry, error) {
		t := tocEntry{track: n, format: lbaFormat}
		if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), cdromReadTOCEntry, uintptr(unsafe.Pointer(&t))); e != 0 {
			return t, fmt.Errorf("%s: read TOC entry %d: %w", dev, n, e)
		}
		return t, nil
	}
	for n := int(hdr[0]); n <= int(hdr[1]); n++ {
		t, err := entry(uint8(n))
		if err != nil {
			return nil, 0, err
		}
		tracks = append(tracks, Track{n, int(t.lba), t.adrCtrl>>4&dataTrack != 0})
	}
	t, err := entry(leadout)
	return tracks, int(t.lba), err
}

// LastSession returns the first block of the last session of a data disc. It has the
// files of the earlier ones as well. Without several sessions, it is 0.
func LastSession(dev string) int64 {
	fd, err := open(dev)
	if err != nil {
		return 0
	}
	defer unix.Close(fd)
	s := struct { // cdrom_multisession
		lba    int32
		later  uint8 // whether there is more than one
		format uint8
		_      [2]uint8
	}{format: lbaFormat}
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), cdromMultisession, uintptr(unsafe.Pointer(&s))); e != 0 || s.later == 0 || s.lba < 0 {
		return 0
	}
	return int64(s.lba)
}

// FirstLayer returns how many bytes are on the first layer of a DVD or Blu-ray, or 0 if
// it has only one, and whether the second layer is read from the inside out like the
// first.
func FirstLayer(dev string, bluray bool) (size int64, parallel bool, err error) {
	fd, err := open(dev)
	if err != nil {
		return 0, false, err
	}
	defer unix.Close(fd)
	if bluray {
		b, err := DiscInformation(fd)
		if err == nil {
			size, err = blurayLayer(b, Size(dev))
		}
		if err != nil {
			err = fmt.Errorf("%s: read the layers: %w", dev, err)
		}
		return size, false, err
	}
	var s dvdStruct // all zero, that asks for the physical format of the first layer
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), dvdReadStruct, uintptr(unsafe.Pointer(&s))); e != 0 {
		return 0, false, fmt.Errorf("%s: read the layers: %w", dev, e)
	}
	size, parallel, err = s.firstLayer(Size(dev))
	if err != nil {
		err = fmt.Errorf("%s: %w", dev, err)
	}
	return size, parallel, err
}

// DiscInformation returns what the drive has read about a Blu-ray.
func DiscInformation(fd int) ([]byte, error) {
	b := make([]byte, 4+4*informationUnit) // for up to 4 layers
	// READ DISC STRUCTURE, for Blu-rays, disc information
	a, err := Command(fd, false, []byte{0xAD, 1, 0, 0, 0, 0, 0, 0, byte(len(b) >> 8), byte(len(b)), 0, 0}, b, 30*time.Second)
	if err == nil && a != (Answer{}) {
		err = fmt.Errorf("no disc information: %+v", a)
	}
	return b, err
}

const informationUnit = 64

// blurayLayer returns what is on the first of 2 layers. The format isn't public. This is
// what a disc with 49.4 GB has told, see the test: a unit for each layer, with the
// last sector of the data on the disc and the first and last one of the layer. As on
// DVDs, the second layer continues with the inverted number. The disc must have as many
// sectors as that gives, or it is not understood.
func blurayLayer(b []byte, disc int64) (int64, error) {
	var units [][]byte
	for b = b[4:]; len(b) >= informationUnit && string(b[:2]) == "DI"; b = b[informationUnit:] {
		units = append(units, b)
	}
	switch len(units) {
	case 0:
		return 0, errors.New("no disc information")
	case 1:
		return 0, nil
	case 2:
	default:
		return 0, fmt.Errorf("%d layers are not supported", len(units))
	}
	number := func(unit, at int) int64 { return int64(binary.BigEndian.Uint32(units[unit][at:])) }
	const last, from, to = 20, 24, 28
	// The end is that of the last unit of 2 sectors
	first := (number(0, to) | 1) - number(0, from) + 1
	second := number(1, last) - number(1, from) + 1
	if first <= 0 || second <= 0 || (first+second)*2048 != disc {
		return 0, fmt.Errorf("%d and %d sectors on the layers don't fit to %d bytes", first, second, disc)
	}
	return first * 2048, nil
}

// dvdStruct is the union dvd_struct, as struct dvd_physical.
type dvdStruct struct {
	_        [2]uint8
	_        [2]uint8
	_        [2]uint8
	layers   uint8 // type: 4 bits, whether the layers are opposite: 1 bit, their number - 1: 2 bits
	_        [5]uint8
	start    uint32 // sectors
	end      uint32
	endFirst uint32 // only if the layers are opposite
	_        [2032]uint8
}

func (s dvdStruct) firstLayer(disc int64) (size int64, parallel bool, err error) {
	if s.layers>>5&3 == 0 {
		return 0, false, nil
	}
	end := s.endFirst
	if parallel = s.layers>>4&1 == 0; parallel {
		end = s.end
	}
	size = (int64(end) - int64(s.start) + 1) * 2048
	// Opposite, the first layer has at least half. Allow for some padding.
	if size <= 0 || size >= disc || !parallel && size < disc/100*49 {
		return 0, false, fmt.Errorf("the drive says that %d of %d bytes are on the first layer", size, disc)
	}
	return size, parallel, nil
}

// Eject opens the tray. Desktops like to mount discs, so unmount if needed.
func Eject(ctx context.Context, dev string) error {
	out, err := exec.CommandContext(ctx, "eject", dev).CombinedOutput()
	if err == nil {
		return nil
	}
	_ = exec.CommandContext(ctx, "udisksctl", "unmount", "--no-user-interaction", "-b", dev).Run()
	if exec.CommandContext(ctx, "eject", dev).Run() == nil {
		return nil
	}
	return fmt.Errorf("eject %s: %w: %s", dev, err, out)
}

// Size returns how much is on the disc in bytes, or 0 if that is unknown.
func Size(dev string) int64 {
	f, err := os.Open(dev)
	if err != nil {
		return 0
	}
	defer f.Close()
	n, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return 0
	}
	return n
}
