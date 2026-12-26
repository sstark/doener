package termimg

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// pty returns both ends of a new pseudo terminal.
func pty(t *testing.T) (master *os.File, slave int) {
	m, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skip(err)
	}
	master = os.NewFile(uintptr(m), "ptmx")
	t.Cleanup(func() { master.Close() })
	if err := unix.IoctlSetPointerInt(m, unix.TIOCSPTLCK, 0); err != nil {
		t.Skip(err)
	}
	n, err := unix.IoctlGetInt(m, unix.TIOCGPTN)
	if err != nil {
		t.Skip(err)
	}
	slave, err = unix.Open(fmt.Sprintf("/dev/pts/%d", n), unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { unix.Close(slave) })
	return master, slave
}

func TestQueryVersion(t *testing.T) {
	for _, c := range []struct {
		name, want string
		answer     []string
	}{
		{"known", "ghostty 1.2.3", []string{"\x1bP>|ghostty 1.2.3\x1b\\\x1b[?62;22;52c"}},
		{"in pieces", "kitty(0.42.1)", []string{"\x1bP>|kit", "ty(0.42.1)\x1b\\", "\x1b[?62;", "c"}},
		{"doesn't know the query", "", []string{"\x1b[?6c"}},
		{"silent", "", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			master, slave := pty(t)
			before, err := unix.IoctlGetTermios(slave, unix.TCGETS)
			if err != nil {
				t.Fatal(err)
			}
			asked := make(chan string, 1)
			go func() {
				var got string
				buf := make([]byte, 64)
				for !strings.HasSuffix(got, "\x1b[c") {
					n, err := master.Read(buf)
					if err != nil {
						break
					}
					got += string(buf[:n])
				}
				asked <- got
				for _, s := range c.answer {
					master.WriteString(s)
					time.Sleep(5 * time.Millisecond)
				}
			}()
			timeout := 5 * time.Second
			if c.answer == nil {
				timeout = 50 * time.Millisecond
			}
			start := time.Now()
			if got := queryVersion(slave, timeout); got != c.want {
				t.Errorf("%q", got)
			}
			if c.answer != nil && time.Since(start) >= timeout {
				t.Error("waited for the timeout")
			}
			if s := <-asked; s != "\x1b[>q\x1b[c" {
				t.Errorf("asked %q", s)
			}
			if after, err := unix.IoctlGetTermios(slave, unix.TCGETS); err != nil || *after != *before {
				t.Error("the settings of the terminal aren't restored")
			}
		})
	}
}
