package pulse

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/sstark/doener/internal/golden"
	"github.com/sstark/doener/internal/kernlog"
	"github.com/sstark/doener/internal/makemkv"
	"github.com/sstark/doener/internal/spot"
)

// Replays recorded rips and compares what doener would have said, and when. A
// recording is a list of file sizes over time, and the messages of the kernel
// from journalctl -k -o json.
func TestReplay(t *testing.T) {
	for name, step := range map[string]Step{
		"rip-261228": {What: "ripping", Total: 25.1e9, Disc: spot.Disc{Bluray: true, DiscSize: 47661318144},
			Titles: []makemkv.Title{{ID: 1, Bytes: 13.2e9, Segments: "3"}, {ID: 2, Bytes: 11.9e9, Segments: "4"}},
			Failed: map[string][]int64{"/BDMV/STREAM/00003.m2ts": {2286612480}, "/BDMV/STREAM/00004.m2ts": {5869467648, 6059126784}}},
	} {
		t.Run(name, func(t *testing.T) {
			kernel, err := os.ReadFile("testdata/" + name + ".kernel")
			if err != nil {
				t.Fatal(err)
			}
			for source, errors := range map[string][]kernlog.ReadError{"kernel": kernlog.Parse(kernel, "sr0"), "nokernel": nil} {
				golden.Check(t, filepath.Join("testdata", name+"."+source+".golden"), replay(t, "testdata/"+name+".sizes", step, errors))
			}
		})
	}
}

var number = regexp.MustCompile(`[\d.–:]+`)

// replay returns what is unusual, each time the kind of message changes. Numbers
// alone don't count, or there would be a line every minute.
func replay(t *testing.T, path string, step Step, errors []kernlog.ReadError) string {
	type state struct {
		at    time.Time
		files []string // title=bytes
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var states []state
	for lines := bufio.NewScanner(bytes.NewReader(b)); lines.Scan(); {
		if f := strings.Fields(lines.Text()); len(f) > 1 && f[0] != "#" {
			var at int64
			if _, err := fmt.Sscan(f[0], &at); err != nil {
				t.Fatal(err)
			}
			states = append(states, state{time.Unix(at, 0), f[1:]})
		}
	}
	local := time.Local
	time.Local = time.UTC
	defer func() { time.Local = local }()

	var out strings.Builder
	start, end := states[0].at, states[len(states)-1].at
	o := NewObserver(step, start)
	before, asked, known := "", start, 0
	for now := start.Add(5 * time.Second); !now.After(end); now = now.Add(5 * time.Second) {
		for len(states) > 1 && !states[1].at.After(now) {
			states = states[1:]
		}
		if now.Sub(asked) >= time.Minute { // as in the engine
			asked = now
			for known < len(errors) && !errors[known].At.After(now) {
				known++
			}
			o.ReadErrors(errors[:known])
		}
		var sum, title, size int64
		for _, f := range states[0].files { // the last is the newest
			if _, err := fmt.Sscanf(f, "%d=%d", &title, &size); err != nil {
				t.Fatal(err)
			}
			sum += size
		}
		progress, _ := o.See(now, sum, fmt.Sprintf("x_t%02d.mkv", title), size, len(states[0].files))
		lines := Unusual(&o.Rip, now)
		if kind := number.ReplaceAllString(strings.Join(lines, "\n"), "#"); kind != before {
			before = kind
			fmt.Fprintf(&out, "%s  title %d, %s\n", now.UTC().Format("15:04:05"), title, progress)
			for _, l := range lines {
				fmt.Fprintln(&out, "         ", l)
			}
		}
	}
	return out.String()
}
