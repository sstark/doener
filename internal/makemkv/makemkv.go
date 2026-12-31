// Package makemkv drives makemkvcon in robot mode.
package makemkv

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sstark/doener/internal/record"
)

// ErrLicense means that MakeMKV itself is expired. No disc will work until
// the user renews the key or updates, so there is no point in going on.
var ErrLicense = errors.New("MakeMKV registration or version has expired")

type Client struct {
	Command   string
	MinLength int
	Stall     time.Duration
	// Problem is called for each message that looks like a problem, if set.
	Problem func(string)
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
	Angle    string // set if there are several
	Output   string // file name MakeMKV will use
	// Languages of the tracks on the disc
	Audio, Subtitles []string
}

type Disc struct {
	Type   string
	Name   string
	Label  string
	Titles []Title
	// Sources maps devices to the only kind of name that Backup takes.
	Sources map[string]string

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
	case "DRV": // index, ..., device
		if len(f) > 6 && f[6] != "" {
			if d.Sources == nil {
				d.Sources = map[string]string{}
			}
			d.Sources[f[6]] = "disc:" + f[0]
		}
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
		case 15:
			t.Angle = v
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

var damageText = regexp.MustCompile(`(?i)occurred while reading|errors of type 'read|hash check|source file .*is corrupt`)

// Damage returns the problems that mean that the disc was not read properly.
// Others are often harmless, like commands that the drive doesn't know.
func Damage(problems []string) (damage []string) {
	for _, p := range problems {
		if damageText.MatchString(p) {
			damage = append(damage, p)
		}
	}
	return damage
}

var readText = regexp.MustCompile(`occurred while reading '(/[^']+)' at offset '(\d+)'`)

// Unread returns the files and offsets that could not be read.
func Unread(problems []string) map[string][]int64 {
	out := map[string][]int64{}
	for _, p := range problems {
		// The same is also reported for the device, but with the offset in the file.
		if m := readText.FindStringSubmatch(p); m != nil && !strings.HasPrefix(m[1], "/dev/") {
			if n, err := strconv.ParseInt(m[2], 10, 64); err == nil {
				out[m[1]] = append(out[m[1]], n)
			}
		}
	}
	return out
}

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
	rec := record.From(ctx)
	rec.Text(record.MakeMKV, fmt.Sprintf("# %s makemkvcon %s\n", time.Now().Format(time.RFC3339), strings.Join(args, " ")))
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
		if line != "" && !strings.HasPrefix(kind, "PRG") { // progress
			rec.Text(record.MakeMKV, strings.TrimRight(line, "\r\n")+"\n")
		}
		if ok {
			f := splitFields(rest)
			if kind == "MSG" && len(f) > 3 {
				license = license || licenseCodes[f[0]] || licenseText.MatchString(f[3])
				if c.Problem != nil && badText.MatchString(f[3]) {
					c.Problem(f[3])
				}
				if badText.MatchString(f[3]) && len(problems) < 20 && !slices.Contains(problems, f[3]) {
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
	rec.Text(record.MakeMKV, fmt.Sprintf("# %s exit: %v, %v\n", time.Now().Format(time.RFC3339), werr, context.Cause(ctx)))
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

// ParseInfo reads what makemkvcon has said about a disc.
func ParseInfo(lines []string) *Disc {
	d := &Disc{}
	for _, l := range lines {
		if kind, rest, ok := strings.Cut(l, ":"); ok {
			d.set(kind, splitFields(rest))
		}
	}
	return d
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

// Backup copies a whole Blu-ray, decrypted, to dir, which must not exist yet.
// Info and Rip can then read it as file:dir.
func (c *Client) Backup(ctx context.Context, source, dir string) ([]string, error) {
	problems, err := c.run(ctx, func(string, []string) {}, "--decrypt", "backup", source, dir)
	if err != nil {
		return problems, problemError("backup", problems, err)
	}
	return problems, nil
}

// Rip saves titles to dir; nil means all of them.
// An error does not mean that nothing was saved: check the directory.
func (c *Client) Rip(ctx context.Context, source, dir string, titles []int) ([]string, error) {
	targets := []string{"all"}
	if titles != nil {
		targets = nil
		for _, t := range titles {
			targets = append(targets, strconv.Itoa(t))
		}
	}
	var problems []string
	var failed error
	for _, target := range targets {
		p, err := c.run(ctx, func(string, []string) {}, "mkv", source, target, dir)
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

// Shuffled returns how many titles are in the largest group that plays the same
// segments in different order.
func (d *Disc) Shuffled() (most int) {
	for _, g := range d.groups() {
		most = max(most, len(g))
	}
	return most
}

// groups puts titles together that play the same segments in different order,
// and leaves out repeats.
func (d *Disc) groups() (out [][]Title) {
	groups := map[string][]Title{}
	var order []string
	repeats := d.Repeats()
	for _, t := range d.Titles {
		if slices.Contains(repeats, t.ID) {
			continue
		}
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
	for _, key := range order {
		out = append(out, groups[key])
	}
	return out
}

// Select returns the titles worth ripping, or nil for all. Copy-protected
// discs repeat the movie as many playlists with shuffled segments, of which
// only one is right. Those in right are known to be; from a group without any
// of them only the first few are kept, the one marked by MakeMKV first. guessed
// is the size of the largest such group. Repeats are left out as well.
func (d *Disc) Select(maxPermutations int, right []int) (ids []int, guessed int) {
	for _, g := range d.groups() {
		if maxPermutations > 0 && len(g) > maxPermutations {
			known := slices.DeleteFunc(slices.Clone(g), func(t Title) bool { return !slices.Contains(right, t.ID) })
			if n := len(known); n > 0 && n <= maxPermutations {
				g = known
			} else {
				guessed = max(guessed, len(g))
				slices.SortStableFunc(g, func(a, b Title) int { return marked(b) - marked(a) })
				g = g[:maxPermutations]
			}
		}
		for _, t := range g {
			ids = append(ids, t.ID)
		}
	}
	if len(ids) == len(d.Titles) {
		return nil, guessed
	}
	slices.Sort(ids)
	return ids, guessed
}

// Repeats returns titles that have nothing of their own: files that are also
// listed as a playlist, and those that merely play several other titles in a
// row, such as "play all" for the extras. Long ones are never among the latter,
// because a movie may be made of pieces that are also listed as titles. Neither
// are variants of an episode.
func (d *Disc) Repeats() (ids []int) {
	if !strings.Contains(d.Type, "Blu-ray") {
		return nil
	}
	longest := 0.0
	for _, t := range d.Titles {
		longest = max(longest, t.Seconds)
	}
	byLength := slices.SortedStableFunc(slices.Values(d.Titles), func(a, b Title) int { return cmp.Compare(b.Seconds, a.Seconds) })
	for _, t := range d.Titles {
		if strings.HasSuffix(t.Source, ".m2ts") && slices.ContainsFunc(d.Titles, func(o Title) bool {
			return strings.Contains(o.Source, ".mpls") && o.Segments == t.Segments && math.Abs(o.Seconds-t.Seconds) <= 1
		}) {
			ids = append(ids, t.ID)
			continue
		}
		left := map[int]bool{}
		for _, s := range segments(t.Segments) {
			left[s] = true
		}
		if len(left) < 2 || t.Seconds > 0.6*longest || d.hasVariant(t) {
			continue
		}
		for _, o := range byLength {
			parts := segments(o.Segments)
			if o.ID == t.ID || len(parts) == 0 || o.Seconds > 0.6*t.Seconds || slices.ContainsFunc(parts, func(s int) bool { return !left[s] }) {
				continue
			}
			for _, s := range parts {
				delete(left, s)
			}
		}
		if len(left) == 0 {
			ids = append(ids, t.ID)
		}
	}
	return ids
}

// hasVariant reports whether another title is just as long and plays some of the
// same segments, but not all, such as an episode with other special effects.
func (d *Disc) hasVariant(t Title) bool {
	if t.Seconds < 10*60 {
		return false
	}
	mine := segments(t.Segments)
	return slices.ContainsFunc(d.Titles, func(o Title) bool {
		other := segments(o.Segments)
		if o.ID == t.ID || math.Abs(o.Seconds-t.Seconds) > 2 || len(other) != len(mine) {
			return false
		}
		shared := 0
		for _, s := range mine {
			if slices.Contains(other, s) {
				shared++
			}
		}
		return shared > 0 && shared < len(mine)
	})
}

// WithClips returns versions of the movie that merely have extras cut in, such
// as the "maximum movie mode": what they have more than another title is also
// there as a number of clips of their own.
func (d *Disc) WithClips() (ids []int) {
	for _, v := range d.Titles {
		if v.Seconds < 60*60 || !strings.Contains(d.Type, "Blu-ray") {
			continue
		}
		if slices.ContainsFunc(d.Titles, func(m Title) bool {
			if m.Seconds >= 0.97*v.Seconds || m.Seconds < 0.5*v.Seconds {
				return false
			}
			movie := segments(m.Segments)
			more := map[int]bool{}
			shared := 0
			for _, s := range segments(v.Segments) {
				if slices.Contains(movie, s) {
					shared++
				} else {
					more[s] = true
				}
			}
			clips, seconds := 0, 0.0
			for _, c := range d.Titles {
				parts := segments(c.Segments)
				if len(parts) == 0 || !strings.Contains(c.Source, ".mpls") || c.Seconds > 0.15*m.Seconds ||
					slices.ContainsFunc(parts, func(s int) bool { return !more[s] }) {
					continue
				}
				for _, s := range parts {
					delete(more, s)
				}
				clips++
				seconds += c.Seconds
			}
			return shared*3 >= len(movie) && clips >= 3 && seconds >= 0.9*(v.Seconds-m.Seconds)
		}) {
			ids = append(ids, v.ID)
		}
	}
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
	set := segments(s)
	if len(set) < 2 {
		return ""
	}
	slices.Sort(set)
	return fmt.Sprint(set)
}

func segments(s string) (set []int) {
	for part := range strings.SplitSeq(s, ",") {
		lo, hi, isRange := strings.Cut(strings.TrimSpace(part), "-")
		a, err := strconv.Atoi(lo)
		if err != nil {
			return nil
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil || b < a || b-a > 10000 {
				return nil
			}
		}
		for ; a <= b; a++ {
			set = append(set, a)
		}
	}
	return set
}
