package termimg

import (
	"regexp"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

var (
	version    = regexp.MustCompile(`\x1bP>\|([^\x1b\x07]*)`)
	attributes = regexp.MustCompile(`\x1b\[\?[0-9;]*c`)
)

// terminalVersion returns what the controlling terminal says it is, such as
// "ghostty 1.2.3", or "" if it doesn't tell. It is only asked once, because
// what is typed meanwhile gets lost.
var terminalVersion = sync.OnceValue(func() string {
	fd, err := unix.Open("/dev/tty", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return ""
	}
	defer unix.Close(fd)
	// Changing the settings from the background would stop the process.
	if group, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP); err != nil || group != unix.Getpgrp() {
		return ""
	}
	return queryVersion(fd, time.Second)
})

func queryVersion(fd int, timeout time.Duration) string {
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return ""
	}
	// Otherwise the answer would be shown, and only arrive with a newline.
	raw := *old
	raw.Lflag &^= unix.ICANON | unix.ECHO | unix.ISIG
	raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &raw); err != nil {
		return ""
	}
	defer unix.IoctlSetTermios(fd, unix.TCSETS, old)

	// Not every terminal knows the first query (XTVERSION), but practically all
	// answer the second one (DA1), so there is no need to wait for the timeout.
	if _, err := unix.Write(fd, []byte("\x1b[>q\x1b[c")); err != nil {
		return ""
	}
	var answer []byte
	buf := make([]byte, 256)
	for deadline := time.Now().Add(timeout); !attributes.Match(answer); {
		left := time.Until(deadline).Milliseconds()
		if left <= 0 {
			break
		}
		n, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, int(left))
		if err == unix.EINTR {
			continue
		}
		if err != nil || n == 0 {
			break
		}
		n, err = unix.Read(fd, buf)
		if err == unix.EINTR {
			continue
		}
		if err != nil || n == 0 {
			break
		}
		answer = append(answer, buf[:n]...)
	}
	if m := version.FindSubmatch(answer); m != nil {
		return string(m[1])
	}
	return ""
}
