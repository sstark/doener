// Package kernlog finds read errors of a drive in the log of the kernel. Not
// every user may read that, and not every system has journalctl.
package kernlog

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const timeout = 20 * time.Second

// ReadError is a place on the disc that could not be read at the first attempt.
// The program that reads it may still have got it later.
type ReadError struct {
	At  time.Time
	Pos int64 // in bytes
}

// Available reports whether the log can be read.
func Available(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "journalctl", "-k", "-q", "-n", "1", "--no-pager").Output()
	return len(bytes.TrimSpace(out)) > 0
}

// ReadErrors returns the errors of the drive since then.
func ReadErrors(ctx context.Context, dev string, since time.Time) ([]ReadError, error) {
	if real, err := filepath.EvalSymlinks(dev); err == nil {
		dev = real
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "journalctl", "-k", "-q", "--no-pager", "-o", "json", "--output-fields=MESSAGE",
		"--since", fmt.Sprintf("@%d", since.Unix())).Output()
	if err != nil {
		return nil, err
	}
	return Parse(out, filepath.Base(dev)), nil
}

// The kernel reports the kind of an error first and then the command:
//
//	sr 3:0:0:0: [sr0] tag#25 Sense Key : Medium Error [current]
//	sr 3:0:0:0: [sr0] tag#25 Add. Sense: L-EC uncorrectable error
//	sr 3:0:0:0: [sr0] tag#25 CDB: Read(10) 28 00 01 01 10 80 00 00 40 00
//
// If the drive itself gives up on a bad spot, it is a Hardware Error (Timeout on
// logical unit). Other kinds are not about the disc, or harmless, like an open tray.
var (
	senseText   = regexp.MustCompile(`\[(\w+)\] tag#(\d+) Sense Key : (.+?) \[`)
	commandText = regexp.MustCompile(`\[(\w+)\] tag#(\d+) CDB: Read\(1[02]\) \w\w \w\w ((?:\w\w ){4})`)
)

// Parse takes what journalctl -o json writes.
func Parse(log []byte, dev string) (out []ReadError) {
	const sector = 2048
	failed := map[string]bool{} // by tag
	lines := bufio.NewScanner(bytes.NewReader(log))
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var entry struct {
			Message any    `json:"MESSAGE"` // no string if there are strange characters in it
			Time    string `json:"__REALTIME_TIMESTAMP"`
		}
		if json.Unmarshal(lines.Bytes(), &entry) != nil {
			continue
		}
		text, _ := entry.Message.(string)
		if m := senseText.FindStringSubmatch(text); m != nil && m[1] == dev {
			failed[m[2]] = m[3] == "Medium Error" || m[3] == "Hardware Error"
		}
		m := commandText.FindStringSubmatch(text)
		if m == nil || m[1] != dev || !failed[m[2]] {
			continue
		}
		delete(failed, m[2])
		n, err := strconv.ParseInt(strings.ReplaceAll(m[3], " ", ""), 16, 64)
		us, terr := strconv.ParseInt(entry.Time, 10, 64)
		if err == nil && terr == nil {
			out = append(out, ReadError{time.UnixMicro(us), n * sector})
		}
	}
	return out
}
