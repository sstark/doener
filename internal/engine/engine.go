// Package engine runs the drives and the queue behind them.
package engine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/sstark/doener/internal/audiobookshelf"
	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/drive"
	"github.com/sstark/doener/internal/fanart"
	"github.com/sstark/doener/internal/httpx"
	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/jellyfin"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/makemkv"
	"github.com/sstark/doener/internal/record"
	"github.com/sstark/doener/internal/version"
)

type Engine struct {
	poll                time.Duration // how often to look for work
	Config              *config.Config
	Store               *job.Store
	ID                  *identify.Identifier
	MKV                 *makemkv.Client
	Art                 *fanart.Client         // nil = no artwork
	Jellyfin            *jellyfin.Client       // nil = none
	Audiobookshelf      *audiobookshelf.Client // nil = none
	videosDue, booksDue bool                   // to be scanned, because something was published; only for the lane that publishes
	shelved             []shelved              // audiobooks whose chapters have to be checked; the same. TODO: remove with https://github.com/audiobookshelf/audiobookshelf/issues/2127
	alerts              chan string            // for the desktop
	images              httpx.Client
	Records             *record.Recorder // nil = off
	Force               bool             // rip duplicates too
}

func New(c *config.Config, s *job.Store) (*Engine, error) {
	x, err := identify.New(c, s)
	if err != nil {
		return nil, err
	}
	fanartKey, err := c.Fanart.Key()
	if err != nil {
		return nil, err
	}
	var videos *jellyfin.Client
	if c.Jellyfin.URL != "" {
		key, err := c.Jellyfin.Key()
		if err != nil {
			return nil, err
		}
		if videos, err = jellyfin.New(c.Jellyfin.URL, key); err != nil {
			return nil, err
		}
	}
	var books *audiobookshelf.Client
	if c.Audiobookshelf.URL != "" {
		key, err := c.Audiobookshelf.Key()
		if err != nil {
			return nil, err
		}
		if books, err = audiobookshelf.New(c.Audiobookshelf.URL, key); err != nil {
			return nil, err
		}
	}
	var records *record.Recorder
	if c.Record {
		records = record.New(c.StateDir, "# doener "+version.String()+"\n"+c.Public(), c.Redactions())
	}
	return &Engine{Records: records, Jellyfin: videos, Audiobookshelf: books, poll: 2 * time.Second, alerts: make(chan string, 10), Config: c, Store: s, ID: x, Art: fanart.New(c.Fanart.URL, fanartKey, c.TMDB.Language), MKV: &makemkv.Client{
		Command: c.MakeMKV.Command, MinLength: c.MakeMKV.MinLength,
		Stall: time.Duration(c.MakeMKV.StallMinutes) * time.Minute,
	}}, nil
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (e *Engine) notify(event, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Printf("%s: %s", event, msg)
	if c := e.Config.NotifyCommand; len(c) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, c[0], append(c[1:len(c):len(c)], event, msg)...).CombinedOutput(); err != nil {
			log.Printf("notify_command: %v: %s", err, out)
		}
	}
}

// Tools lists the programs that are needed.
func Tools(c *config.Config) []string {
	tools := []string{c.MakeMKV.Command, c.CD.Command, "ffmpeg", "ffprobe", "flac", "metaflac", "eject"}
	if c.Encode.Enabled {
		tools = append(tools, c.Encode.Command)
	}
	if c.AcoustID.URL != "" {
		tools = append(tools, "fpcalc")
	}
	return tools
}

// start takes the worker lock and cleans up after a crash.
func (e *Engine) start() (release func(), err error) {
	for _, t := range Tools(e.Config) {
		if _, err := exec.LookPath(t); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(e.Config.StagingDir, 0o755); err != nil {
		return nil, err
	}
	if release, err = e.Store.LockWorker(); err != nil {
		return nil, err
	}
	jobs, err := e.Store.List()
	if err != nil {
		release()
		return nil, err
	}
	for _, j := range jobs {
		if j.State == job.Ripping {
			e.abandon(j, "interrupted")
		}
	}
	return release, nil
}

// Run loops until ctx is cancelled. With once, it handles the discs that are
// in the drives now, works off the queue and returns.
func (e *Engine) Run(ctx context.Context, once bool) error {
	release, err := e.start()
	if err != nil {
		return err
	}
	defer release()
	drives := e.Config.Drives
	if len(drives) == 0 {
		drives = drive.Detect()
	}
	if len(drives) == 0 {
		return errors.New("no optical drive found")
	}

	if f := e.Config.MakeMKV.KeyFile; f != "" {
		// Not fatal: MakeMKV may still have a valid key.
		if err := e.MKV.Register(ctx, f); err != nil {
			e.notify("error", "%v", err)
		}
	}

	space, stop := context.WithCancel(ctx)
	defer stop()
	go e.watchSpace(space)
	if e.Config.DesktopNotifications && isService() {
		popups, stop := context.WithCancel(ctx)
		defer stop()
		go e.popups(popups)
	}

	var rippers, worker sync.WaitGroup
	ripped := make(chan struct{})
	for _, dev := range drives {
		rippers.Go(func() { e.watch(ctx, dev, once) })
	}
	worker.Go(func() { e.work(ctx, ripped) })
	rippers.Wait()
	close(ripped)
	worker.Wait()
	return nil
}

// Process works off the queue without touching the drives.
func (e *Engine) Process(ctx context.Context) error {
	release, err := e.start()
	if err != nil {
		return err
	}
	defer release()
	space, stop := context.WithCancel(ctx)
	defer stop()
	go e.watchSpace(space)
	e.drain(ctx)
	return nil
}

// watch is the loop for one drive.
func (e *Engine) watch(ctx context.Context, dev string, once bool) {
	log.Printf("%s: waiting for discs", dev)
	handled := false // the current disc is finished but still in the drive
	lastErr := ""
	for ctx.Err() == nil {
		m, err := drive.Status(dev)
		if err != nil {
			if err.Error() != lastErr {
				log.Print(err)
				lastErr = err.Error()
			}
			m = drive.None
		} else {
			lastErr = ""
		}
		switch {
		case m == drive.None:
			handled = false
			if once {
				log.Printf("%s: no disc", dev)
				return
			}
		case handled:
		default:
			if !e.rip(ctx, dev, m) {
				break // not finished: try again
			}
			handled = true
			if e.Config.Eject && ctx.Err() == nil {
				if err := drive.Eject(ctx, dev); err != nil {
					log.Print(err)
				}
			}
			if once {
				return
			}
			if ctx.Err() == nil {
				e.notify("swap", "%s is ready for the next disc", dev)
			}
		}
		sleep(ctx, e.poll)
	}
}

// waitForSpace blocks until the rip fits. It returns false if the disc was
// taken out.
func (e *Engine) waitForSpace(ctx context.Context, dev string, need int64) bool {
	need += int64(e.Config.MinFreeGB) << 30
	told := false
	for ctx.Err() == nil {
		free, err := e.free()
		if err != nil {
			log.Print(err)
			return true
		}
		if free >= need {
			return true
		}
		if !told {
			e.alert("not enough space in %s: %d GB needed, %d GB free. Waiting.", e.Config.StagingDir, need>>30, free>>30)
			told = true
		}
		sleep(ctx, 30*time.Second)
		if m, err := drive.Status(dev); err == nil && m == drive.None {
			return false
		}
	}
	return false
}

// watchSpace warns when the space runs out during a rip or an encoding, or
// because of other programs.
func (e *Engine) watchSpace(ctx context.Context) {
	for low := false; ctx.Err() == nil; sleep(ctx, 30*time.Second) {
		low = e.checkSpace(low)
	}
}

// checkSpace warns once, and again only after there was clearly enough space.
func (e *Engine) checkSpace(low bool) bool {
	free, err := e.free()
	limit := int64(e.Config.MinFreeGB) << 30
	switch {
	case err != nil: // waitForSpace reports it
	case !low && free < limit:
		e.alert("space is running out in %s: only %.1f GB free", e.Config.StagingDir, float64(free)/(1<<30))
		return true
	case low && free >= limit+limit/10:
		log.Printf("enough space again in %s: %d GB free", e.Config.StagingDir, free>>30)
		return false
	}
	return low
}

// alert is an error that also shows up on the desktop.
func (e *Engine) alert(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	select {
	case e.alerts <- msg:
	default: // nobody shows them
	}
	e.notify("error", "%s", msg)
}

// free returns the free space in the staging area.
func (e *Engine) free() (int64, error) {
	var st unix.Statfs_t
	err := unix.Statfs(e.Config.StagingDir, &st)
	return int64(st.Bavail) * st.Bsize, err
}

// abandon marks an unfinished rip as failed and removes its incomplete files.
func (e *Engine) abandon(j *job.Job, reason string) {
	if err := os.RemoveAll(j.Dir); err != nil {
		log.Print(err)
	}
	e.update(j.ID, func(j *job.Job) {
		j.State, j.Error, j.Progress, j.Files, j.Rip = job.Failed, reason, "", nil, nil
		j.Logf("%s", reason)
	})
}

func (e *Engine) update(id string, fn func(*job.Job)) *job.Job {
	j, err := e.Store.Update(id, func(j *job.Job) error { fn(j); return nil })
	if err != nil {
		log.Printf("%s: can't save the job: %v", id, err)
		return &job.Job{ID: id, State: job.Failed}
	}
	return j
}

func abs(j *job.Job, name string) string { return filepath.Join(j.Dir, name) }
