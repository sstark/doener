package drive

import (
	"fmt"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// sgHeader is sg_io_hdr from scsi/sg.h
type sgHeader struct {
	interfaceID    int32
	direction      int32
	cmdLen         uint8
	maxSense       uint8
	iovecCount     uint16
	length         uint32
	data           unsafe.Pointer
	cmd            unsafe.Pointer
	sense          unsafe.Pointer
	timeout        uint32 // ms
	flags          uint32
	packID         int32
	userPtr        uintptr
	status         uint8
	maskedStatus   uint8
	msgStatus      uint8
	senseWritten   uint8
	hostStatus     uint16
	driverStatus   uint16
	resid          int32
	duration, info uint32
}

// Answer is how the drive reacted to a command. All zero means that it worked.
type Answer struct {
	Host   uint16 // what the kernel says, 3 is a timeout
	Status uint8
	// If there is a status: what went wrong
	Key, ASC, ASCQ uint8
}

// Command sends a SCSI command to the drive. It reads into buf, or writes what is in it.
func Command(fd int, write bool, cmd, buf []byte, timeout time.Duration) (a Answer, err error) {
	const (
		sgIO       = 0x2285
		toDevice   = -2
		fromDevice = -3
	)
	sense := make([]byte, 32)
	h := sgHeader{interfaceID: 'S', direction: fromDevice, cmdLen: uint8(len(cmd)), maxSense: uint8(len(sense)), length: uint32(len(buf)),
		data: unsafe.Pointer(&buf[0]), cmd: unsafe.Pointer(&cmd[0]), sense: unsafe.Pointer(&sense[0]), timeout: uint32(timeout.Milliseconds())}
	if write {
		h.direction = toDevice
	}
	_, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), sgIO, uintptr(unsafe.Pointer(&h)))
	runtime.KeepAlive(sense)
	if e != 0 {
		return a, fmt.Errorf("command %#x: %w", cmd[0], e)
	}
	a = Answer{Host: h.hostStatus, Status: h.status}
	if h.status != 0 {
		a.Key, a.ASC, a.ASCQ = sense[2]&15, sense[12], sense[13]
		if sense[0]&0x7F >= 0x72 { // the other format
			a.Key, a.ASC, a.ASCQ = sense[1]&15, sense[2], sense[3]
		}
	}
	return a, nil
}
