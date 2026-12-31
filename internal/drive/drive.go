// Package drive talks to optical drives through the Linux cdrom ioctls.
package drive

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Values from linux/cdrom.h
const (
	cdromReadTOCHdr   = 0x5305
	cdromReadTOCEntry = 0x5306
	cdromDriveStatus  = 0x5326
	cdromDiscStatus   = 0x5327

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
