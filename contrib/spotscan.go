//go:build ignore

// Spotscan checks what internal/spot says with marks painted on a disc. It looks for
// places that can't be read and tells how far from the edge they should be, so that
// this can be compared with a ruler.
//
//	systemctl --user stop doener      # it would rip the disc
//	go run contrib/spotscan.go [/dev/sr0]
//
// Take a disc you can spare and scan it once before painting: what is found now are
// old scratches. Then paint marks on the shiny side with a water-soluble pen, about
// 2 mm wide and 10 mm long, along the track. Smaller ones may be corrected by the drive.
// Measure both edges of each from the outer edge of the disc, before looking at the
// result. No stickers, they can come off in the drive.
//
// The disc is not read completely, only one turn about every 0.5 mm, and more only to
// find the edges of a mark, to 0.05 mm. Thinner scratches can be missed. On CDs also
// errors that a player would conceal count, on others only what can't be corrected.
//
// To spare the drive, it reads slowly, pauses after each failure, gives up after too
// many, and asks the drive to retry less. That is undone at the end, also after Ctrl-C.
// If the script is killed, turn the drive off and on.
package main

import (
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math"
	"math/bits"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/sstark/doener/internal/cdda"
	"github.com/sstark/doener/internal/drive"
	"github.com/sstark/doener/internal/spot"
	"golang.org/x/sys/unix"
)

// A kind of disc and how to sample it, in sectors. A turn is what the outermost
// turn has at most, so that a sample can't miss a mark beside it. A step is about
// 0.05 mm. The speed is in units of 177 kB/s, as for CDs.
type kind struct {
	name              string
	turn, step, speed int
}

var (
	cd     = kind{"CD", 24, 300, 8}
	dvd    = kind{"DVD", 80, 1900, 16}
	bluray = kind{"Blu-ray", 224, 10000, 50}
)

const (
	edge   = 60.
	hole   = 7.5
	coarse = 10 // steps from one sample to the next, while looking for marks
	// Failed commands, not C2 errors.
	pause       = 3 * time.Second
	maxFailures = 100
)

var (
	failures    int
	errFailures = errors.New("too many failures, stopped to spare the drive")
	errStopped  = errors.New("interrupted")
)

func main() {
	log.SetFlags(0)
	dev := "/dev/sr0"
	if len(os.Args) > 1 {
		dev = os.Args[1]
	}
	if name := busy(); name != "" {
		log.Fatalf("%s is running and may use the drive, stop it first", name)
	}
	if err := run(dev); err != nil {
		log.Fatal(err)
	}
}

// busy returns the name of a program that would get in the way.
func busy() string {
	names, _ := filepath.Glob("/proc/[0-9]*/comm")
	for _, n := range names {
		b, _ := os.ReadFile(n)
		switch s := strings.TrimSpace(string(b)); s {
		case "doener", "makemkvcon", "cdparanoia", "cd-paranoia":
			return s
		}
	}
	return ""
}

func run(dev string) error {
	// The kernel only lets those change settings who may write.
	fd, err := unix.Open(dev, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		fd, err = unix.Open(dev, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	}
	if err != nil {
		return fmt.Errorf("open %s: %w", dev, err)
	}
	defer unix.Close(fd)
	k, err := profile(fd)
	if err != nil {
		return err
	}
	var sectors int
	var where func(sector int) spot.Ring
	var read func(sector, n int) (string, error)
	if k == cd {
		tracks, leadout, err := drive.ReadTOC(dev)
		if err != nil {
			return err
		}
		const pregap = 150 // the program starts 2 seconds before sector 0
		length := leadout + pregap
		if toc, _, err := cdda.BuildTOC(tracks, leadout); err == nil {
			length = toc.Leadout // without a data session
		}
		sectors = length - pregap
		where = func(s int) spot.Ring { return spot.CD(length, s+pregap, s+pregap) }
		read = func(s, n int) (string, error) { return readCD(fd, s, n) }
		fmt.Printf("CD, %d sectors, %.1f minutes\n", sectors, float64(sectors)/75/60)
		end := where(sectors)
		fmt.Printf("the recorded area should end %.1f–%.1f mm from the outer edge\n", edge-end.To+spot.Tolerance, edge-end.From-spot.Tolerance)
	} else {
		size := drive.Size(dev)
		if size == 0 {
			return errors.New("can't find out the size of the disc")
		}
		sectors = int(size / 2048)
		disc := spot.Disc{Bluray: k == bluray, DiscSize: size}
		read = func(s, n int) (string, error) { return readData(fd, s, n) }
		fmt.Printf("%s, %d sectors, %.2f GB\n", k.name, sectors, float64(size)/1e9)
		if disc.FirstLayer, disc.Parallel, err = drive.FirstLayer(dev, k == bluray); err != nil {
			fmt.Println(err)
			if b, err := drive.DiscInformation(fd); k == bluray && err == nil {
				fmt.Print("what the drive tells about the disc:\n", hex.Dump(b))
			}
		}
		switch {
		case disc.FirstLayer == 0:
			fmt.Println("no second layer is known")
		case disc.Parallel:
			fmt.Printf("2 layers, the first one has %d sectors, both are read from the inside out\n", disc.FirstLayer/2048)
		default:
			fmt.Printf("2 layers, the first one has %d sectors, the second one is read from the outside in\n", disc.FirstLayer/2048)
		}
		where = func(s int) spot.Ring { return disc.Video(int64(s) * 2048) }
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	defer spare(fd, k)()

	found, samples, err := scan(k, sectors, func(s, n int) (string, error) {
		select {
		case <-stop:
			return "", errStopped
		default:
		}
		if failures >= maxFailures {
			return "", errFailures
		}
		return read(s, n)
	}, func(s int) {
		fmt.Fprintf(os.Stderr, "\r%3d%%, %d failures ", 100*s/sectors, failures)
	})
	fmt.Fprintln(os.Stderr)
	// What was found until an error is still worth something.
	fmt.Printf("%d samples, %d marks\n", samples, len(found))
	for _, m := range found {
		inner, outer := m.radii(where)
		fmt.Printf("sectors %d–%d (%s): %.1f–%.1f mm from the outer edge, %.1f–%.1f mm from the hole\n",
			m.sectors[0], m.sectors[len(m.sectors)-1], m.why, edge-outer, edge-inner, inner-hole, outer-hole)
	}
	return err
}

// spare makes the drive slower and less stubborn. It returns how to undo that.
func spare(fd int, k kind) (undo func()) {
	const selectSpeed = 0x5322 // CDROM_SELECT_SPEED
	if err := unix.IoctlSetInt(fd, selectSpeed, k.speed); err != nil {
		log.Printf("the drive can't be slowed down: %v", err)
	}
	old, err := retries(fd, 1)
	if err != nil {
		log.Printf("the drive retries as often as it likes: %v", err)
	} else {
		log.Printf("the drive retries once instead of %d times", old)
	}
	return func() {
		_ = unix.IoctlSetInt(fd, selectSpeed, 0) // as fast as it can
		if err == nil {
			if _, err := retries(fd, old); err != nil {
				log.Printf("the drive still retries only once, turn it off and on: %v", err)
			}
		}
	}
}

// retries sets how often the drive tries to read a bad sector, and returns how often
// it did before.
func retries(fd int, n byte) (old byte, err error) {
	const header, count = 8, 3
	get := func() ([]byte, error) {
		b := make([]byte, 64)
		// MODE SENSE, the page for error recovery
		if why, err := command(fd, []byte{0x5A, 8, 1, 0, 0, 0, 0, 0, byte(len(b)), 0}, b); err != nil || why != "" {
			return nil, failure(why, err)
		}
		start := header + int(b[6])<<8 + int(b[7])
		if start+2 > len(b) || b[start]&0x3F != 1 || b[start+1] < 2 || start+2+int(b[start+1]) > len(b) {
			return nil, errors.New("unexpected answer about error recovery")
		}
		return b[start : start+2+int(b[start+1])], nil
	}
	page, err := get()
	if err != nil {
		return 0, err
	}
	old = page[count]
	if old == n {
		return old, nil
	}
	b := append(make([]byte, header), page...)
	b[header] &= 0x3F // this bit is only for reading
	b[header+count] = n
	// MODE SELECT, without saving it permanently
	if why, err := transfer(fd, true, []byte{0x55, 0x10, 0, 0, 0, 0, 0, 0, byte(len(b)), 0}, b); err != nil || why != "" {
		return old, failure(why, err)
	}
	if page, err = get(); err == nil && page[count] != n {
		err = errors.New("the drive ignores it")
	}
	return old, err
}

// A mark is a series of bad samples.
type mark struct {
	sectors []int  // in order, the first and the last are its edges
	why     string // of the first sample found
}

// radii returns how far the mark is from the centre, without the tolerance. It can
// reach over the end of a layer, so its edges aren't enough. If it isn't known where
// a layer ends, or how fast a CD was recorded, this is wider than the mark.
func (m mark) radii(where func(int) spot.Ring) (inner, outer float64) {
	inner = math.Inf(1)
	for _, s := range m.sectors {
		r := where(s)
		inner, outer = min(inner, r.From+spot.Tolerance), max(outer, r.To-spot.Tolerance)
	}
	return inner, outer
}

// scan finds marks with few samples, and then their edges.
func scan(k kind, sectors int, read func(sector, n int) (string, error), progress func(sector int)) (found []mark, n int, err error) {
	sample := func(s int) (string, error) {
		progress(s)
		why, err := read(s, k.turn)
		if err != nil {
			return "", fmt.Errorf("sector %d: %w", s, err)
		}
		n++
		return why, nil
	}
	// narrow returns the bad sector that is next to a good one. After an error it is
	// the best known.
	narrow := func(good, bad int) (int, error) {
		for good-bad > k.step || bad-good > k.step {
			middle := good + (bad-good)/2
			why, err := sample(middle)
			if err != nil {
				return bad, err
			}
			if why != "" {
				bad = middle
			} else {
				good = middle
			}
		}
		return bad, nil
	}
	inside := false
	for s := 0; s+k.turn <= sectors; s += coarse * k.step {
		why, err := sample(s)
		if err != nil {
			return found, n, err
		}
		before := s - coarse*k.step
		switch {
		case why != "" && inside:
			m := &found[len(found)-1]
			m.sectors = append(m.sectors, s)
		case why != "":
			found = append(found, mark{[]int{s}, why})
			if s > 0 {
				first, err := narrow(before, s)
				if first != s {
					found[len(found)-1].sectors = []int{first, s}
				}
				if err != nil {
					return found, n, err
				}
			}
		case inside:
			m := &found[len(found)-1]
			last, err := narrow(s, before)
			if last != before {
				m.sectors = append(m.sectors, last)
			}
			if err != nil {
				return found, n, err
			}
		}
		inside = why != ""
	}
	return found, n, nil
}

// readCD returns what is wrong with the sectors, or nothing.
func readCD(fd, sector, n int) (string, error) {
	const size, flags = 2352, 294 // flags have a bit for each byte
	buf := make([]byte, n*(size+flags))
	// READ CD, everything in the sectors and the C2 error flags
	why, err := command(fd, []byte{0xBE, 0, byte(sector >> 24), byte(sector >> 16), byte(sector >> 8), byte(sector),
		byte(n >> 16), byte(n >> 8), byte(n), 0xFA, 0, 0}, buf)
	if why != "" || err != nil {
		return why, err
	}
	wrong := 0
	for i := range n {
		for _, b := range buf[i*(size+flags)+size : (i+1)*(size+flags)] {
			wrong += bits.OnesCount8(b)
		}
	}
	if wrong > 0 {
		return fmt.Sprintf("%d bytes with C2 errors", wrong), nil
	}
	return "", nil
}

func readData(fd, sector, n int) (string, error) {
	const most = 16 // the unit of error correction of DVDs, half of that of Blu-rays
	buf := make([]byte, most*2048)
	for n > 0 {
		c := min(n, most)
		why, err := command(fd, []byte{0x28, 0, byte(sector >> 24), byte(sector >> 16), byte(sector >> 8), byte(sector), 0, 0, byte(c), 0}, buf[:c*2048])
		if why != "" || err != nil {
			return why, err
		}
		sector, n = sector+c, n-c
	}
	return "", nil
}

func profile(fd int) (kind, error) {
	b := make([]byte, 8)
	why, err := command(fd, []byte{0x46, 0, 0, 0, 0, 0, 0, 0, byte(len(b)), 0}, b) // GET CONFIGURATION
	if err != nil || why != "" {
		return kind{}, fmt.Errorf("what kind of disc is this? %w", failure(why, err))
	}
	switch p := int(b[6])<<8 | int(b[7]); {
	case p >= 0x08 && p <= 0x0A:
		return cd, nil
	case p >= 0x10 && p <= 0x2B:
		return dvd, nil
	case p >= 0x40 && p <= 0x43:
		return bluray, nil
	default:
		return kind{}, fmt.Errorf("no disc, or an unknown kind (profile %#x)", p)
	}
}

// command sends a command to the drive that reads into buf. If the disc is to blame
// for a failure, it returns why; an error is anything else.
func command(fd int, cmd, buf []byte) (string, error) {
	why, err := transfer(fd, false, cmd, buf)
	if why != "" {
		failures++
		time.Sleep(pause)
	}
	return why, err
}

func failure(why string, err error) error {
	if err != nil {
		return err
	}
	return errors.New(why)
}

func transfer(fd int, write bool, cmd, buf []byte) (string, error) {
	const hostTimeout = 3
	for try := 0; ; try++ {
		a, err := drive.Command(fd, write, cmd, buf, time.Minute)
		switch {
		case err != nil:
			return "", err
		case a.Host == hostTimeout:
			return "timeout", nil
		case a.Host != 0:
		case a.Status == 0, a.Key == 1: // recovered
			return "", nil
		case a.Key == 3:
			return fmt.Sprintf("medium error %02x/%02x", a.ASC, a.ASCQ), nil
		case a.Key == 4:
			return fmt.Sprintf("hardware error %02x/%02x", a.ASC, a.ASCQ), nil
		case a.Key == 5 && a.ASC == 0x6F:
			return "", errors.New("the disc is encrypted and the drive is locked. Run \"makemkvcon info dev:/dev/sr0\" once, and try again without ejecting")
		case (a.Key == 2 || a.Key == 6) && try < 30: // spinning up, or it was reset
			time.Sleep(time.Second)
			continue
		}
		return "", fmt.Errorf("command %#x: %+v", cmd[0], a)
	}
}
