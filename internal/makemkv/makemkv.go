// Package makemkv drives makemkvcon in robot mode.
package makemkv

import (
	"bufio"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ErrLicense means that MakeMKV itself is expired. No disc will work until
// the user renews the key or updates, so there is no point in going on.
var ErrLicense = errors.New("MakeMKV registration or version has expired")

type Client struct {
	Command   string
	MinLength int
	Stall     time.Duration
}

type Title struct {
	ID       int
	Name     string
	Comment  string
	Seconds  float64
	Bytes    int64
	Chapters int
	Source   string // e.g. 00800.mpls
	Segments string // e.g. 1,2,5-7
	Output   string // file name MakeMKV will use
	// Languages of the tracks on the disc
	Audio, Subtitles []string
}

type Disc struct {
	Type   string
	Name   string
	Label  string
	Titles []Title

	track string // type of the current track, while parsing
}

// Fingerprint identifies the pressing, independent of the drive.
func (d *Disc) Fingerprint() string {
	h := sha1.New()
	fmt.Fprintln(h, d.Type, d.Label)
	for _, t := range d.Titles {
		fmt.Fprintln(h, t.Seconds, t.Bytes, t.Chapters, t.Segments)
	}
	return fmt.Sprintf("video:%x", h.Sum(nil))
}

// splitFields parses the comma separated, partly quoted robot format.
func splitFields(s string) []string {
	var out []string
	var b strings.Builder
	quoted := false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && quoted && i+1 < len(s):
			i++
			b.WriteByte(s[i])
		case c == '"':
			quoted = !quoted
		case c == ',' && !quoted:
			out = append(out, b.String())
			b.Reset()
		default:
			b.WriteByte(c)
		}
	}
	return append(out, b.String())
}

func parseDuration(s string) float64 {
	var sec float64
	for part := range strings.SplitSeq(s, ":") {
		n, _ := strconv.Atoi(part)
		sec = sec*60 + float64(n)
	}
	return sec
}

func (d *Disc) set(kind string, f []string) {
	attr := func(i int) (int, string) {
		if len(f) <= i+2 {
			return -1, ""
		}
		n, err := strconv.Atoi(f[i])
		if err != nil {
			return -1, ""
		}
		return n, f[i+2]
	}
	switch kind {
	case "CINFO":
		switch id, v := attr(0); id {
		case 1:
			d.Type = v
		case 2:
			d.Name = v
		case 32:
			d.Label = v
		}
	case "SINFO": // title, stream, attribute, code, value
		if len(f) < 5 {
			return
		}
		n, _ := strconv.Atoi(f[0])
		i := slices.IndexFunc(d.Titles, func(t Title) bool { return t.ID == n })
		switch {
		case i < 0:
		case f[2] == "1": // type
			d.track = f[3]
		case f[2] == "3" && d.track == "6202":
			d.Titles[i].Audio = append(d.Titles[i].Audio, f[4])
		case f[2] == "3" && d.track == "6203":
			d.Titles[i].Subtitles = append(d.Titles[i].Subtitles, f[4])
		}
	case "TINFO":
		n, err := strconv.Atoi(f[0])
		if err != nil {
			return
		}
		i := slices.IndexFunc(d.Titles, func(t Title) bool { return t.ID == n })
		if i < 0 {
			d.Titles = append(d.Titles, Title{ID: n})
			i = len(d.Titles) - 1
		}
		t := &d.Titles[i]
		switch id, v := attr(1); id {
		case 2:
			t.Name = v
		case 8:
			t.Chapters, _ = strconv.Atoi(v)
		case 9:
			t.Seconds = parseDuration(v)
		case 11:
			t.Bytes, _ = strconv.ParseInt(v, 10, 64)
		case 16:
			t.Source = v
		case 26:
			t.Segments = v
		case 27:
			t.Output = v
		case 49:
			t.Comment = v
		}
	}
}

// Messages that say MakeMKV refuses to work, whatever the disc.
var licenseCodes = map[string]bool{"5021": true, "5055": true}
var licenseText = regexp.MustCompile(`(?i)too old|evaluation period has expired|registration key .*(expired|invalid)`)

// Problems worth showing to the user.
var badText = regexp.MustCompile(`(?i)error|fail|corrupt|invalid|too old|expired`)

// run starts makemkvcon and feeds each line to handle. It returns the
// messages that look like problems.
func (c *Client) run(ctx context.Context, handle func(kind string, fields []string), args ...string) (problems []string, err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	args = append([]string{"-r", "--progress=-same", fmt.Sprintf("--minlength=%d", c.MinLength)}, args...)
	cmd := exec.CommandContext(ctx, c.Command, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 20 * time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	stall := time.AfterFunc(c.Stall, func() {
		cancel(fmt.Errorf("MakeMKV was silent for %v", c.Stall))
	})
	defer stall.Stop()

	license := false
	r := bufio.NewReader(out)
	for {
		line, rerr := r.ReadString('\n')
		stall.Reset(c.Stall)
		kind, rest, ok := strings.Cut(strings.TrimRight(line, "\r\n"), ":")
		if ok {
			f := splitFields(rest)
			if kind == "MSG" && len(f) > 3 {
				license = license || licenseCodes[f[0]] || licenseText.MatchString(f[3])
				if badText.MatchString(f[3]) && len(problems) < 20 {
					problems = append(problems, f[3])
				}
			}
			handle(kind, f)
		}
		if rerr != nil {
			if rerr != io.EOF {
				err = rerr
			}
			break
		}
	}
	werr := cmd.Wait()
	switch {
	case context.Cause(ctx) != nil:
		return problems, context.Cause(ctx)
	case license:
		return problems, ErrLicense
	case err != nil:
		return problems, err
	}
	return problems, werr
}

// Register makes sure that MakeMKV knows the key in keyFile.
func (c *Client) Register(ctx context.Context, keyFile string) error {
	b, err := os.ReadFile(keyFile)
	if err != nil {
		return err
	}
	key := strings.TrimSpace(string(b))
	if key == "" {
		return fmt.Errorf("%s is empty", keyFile)
	}
	if home, err := os.UserHomeDir(); err == nil {
		settings, err := os.ReadFile(filepath.Join(home, ".MakeMKV", "settings.conf"))
		if err == nil && strings.Contains(string(settings), key) {
			return nil
		}
	}
	// makemkvcon takes a file or the key itself. Prefer the file, because
	// arguments are visible to other users.
	if exec.CommandContext(ctx, c.Command, "reg", keyFile).Run() == nil {
		return nil
	}
	out, err := exec.CommandContext(ctx, c.Command, "reg", key).CombinedOutput()
	if err != nil {
		return fmt.Errorf("registering MakeMKV: %w: %s", err, strings.ReplaceAll(strings.TrimSpace(string(out)), key, "<key>"))
	}
	return nil
}

func problemError(what string, problems []string, err error) error {
	if errors.Is(err, ErrLicense) || errors.Is(err, context.Canceled) {
		return err
	}
	msg := what
	if len(problems) > 0 {
		msg += ": " + problems[len(problems)-1]
	}
	if err != nil {
		return fmt.Errorf("%s: %w", msg, err)
	}
	return errors.New(msg)
}

// Info scans the disc. source is e.g. dev:/dev/sr0.
func (c *Client) Info(ctx context.Context, source string) (*Disc, error) {
	d := &Disc{}
	problems, err := c.run(ctx, d.set, "info", source)
	if len(d.Titles) > 0 && !errors.Is(err, ErrLicense) && ctx.Err() == nil {
		return d, nil // the exit code is not reliable
	}
	return nil, problemError("no usable titles found", problems, err)
}

// Rip saves titles to dir; nil means all of them. progress gets 0..1.
// An error does not mean that nothing was saved: check the directory.
func (c *Client) Rip(ctx context.Context, source, dir string, titles []int, progress func(float64)) ([]string, error) {
	targets := []string{"all"}
	if titles != nil {
		targets = nil
		for _, t := range titles {
			targets = append(targets, strconv.Itoa(t))
		}
	}
	var problems []string
	var failed error
	for i, target := range targets {
		p, err := c.run(ctx, func(kind string, f []string) {
			if kind != "PRGV" || len(f) < 3 {
				return
			}
			total, _ := strconv.ParseFloat(f[1], 64)
			maximum, _ := strconv.ParseFloat(f[2], 64)
			if maximum > 0 {
				progress((float64(i) + total/maximum) / float64(len(targets)))
			}
		}, "mkv", source, target, dir)
		problems = append(problems, p...)
		if errors.Is(err, ErrLicense) || ctx.Err() != nil {
			return problems, err
		}
		if err != nil {
			failed = problemError("title "+target, p, err)
		}
	}
	return problems, failed
}

// Select returns the titles worth ripping, or nil for all. Copy-protected
// discs repeat the movie as many playlists with shuffled segments; from each
// such group only the first few are kept, the one marked by MakeMKV first.
func (d *Disc) Select(maxPermutations int) []int {
	groups := map[string][]Title{}
	var order []string
	for _, t := range d.Titles {
		key := segmentSet(t.Segments)
		if key == "" || !strings.Contains(d.Type, "Blu-ray") {
			// On DVDs segments are numbered per title and say nothing.
			key = fmt.Sprint("title ", t.ID)
		} else {
			key = fmt.Sprint(t.Seconds, key) // shuffling keeps the length
		}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], t)
	}
	var ids []int
	for _, key := range order {
		g := groups[key]
		slices.SortStableFunc(g, func(a, b Title) int { return marked(b) - marked(a) })
		if maxPermutations > 0 && len(g) > maxPermutations {
			g = g[:maxPermutations]
		}
		for _, t := range g {
			ids = append(ids, t.ID)
		}
	}
	if len(ids) == len(d.Titles) {
		return nil
	}
	slices.Sort(ids)
	return ids
}

func marked(t Title) int {
	if strings.Contains(t.Name+t.Comment, "FPL_MainFeature") {
		return 1
	}
	return 0
}

// segmentSet normalizes "3,1-2" to the sorted set of segments. Titles made of
// a single segment are never permutations.
func segmentSet(s string) string {
	var set []int
	for part := range strings.SplitSeq(s, ",") {
		lo, hi, isRange := strings.Cut(strings.TrimSpace(part), "-")
		a, err := strconv.Atoi(lo)
		if err != nil {
			return ""
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil || b < a || b-a > 10000 {
				return ""
			}
		}
		for ; a <= b; a++ {
			set = append(set, a)
		}
	}
	if len(set) < 2 {
		return ""
	}
	slices.Sort(set)
	return fmt.Sprint(set)
}
