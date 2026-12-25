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

	"git.home/seb/doener/internal/acoustid"
	"git.home/seb/doener/internal/config"
	"git.home/seb/doener/internal/discdb"
	"git.home/seb/doener/internal/drive"
	"git.home/seb/doener/internal/fanart"
	"git.home/seb/doener/internal/gnudb"
	"git.home/seb/doener/internal/httpx"
	"git.home/seb/doener/internal/identify"
	"git.home/seb/doener/internal/job"
	"git.home/seb/doener/internal/llm"
	"git.home/seb/doener/internal/makemkv"
	"git.home/seb/doener/internal/musicbrainz"
	"git.home/seb/doener/internal/tmdb"
)

type Engine struct {
	Config *config.Config
	Store  *job.Store
	ID     *identify.Identifier
	MKV    *makemkv.Client
	Art    *fanart.Client // nil = no artwork
	images httpx.Client
	Force  bool // rip duplicates too
}

func New(c *config.Config, s *job.Store) (*Engine, error) {
	key, err := c.TMDB.Key()
	if err != nil {
		return nil, err
	}
	fanartKey, err := c.Fanart.Key()
	if err != nil {
		return nil, err
	}
	x := &identify.Identifier{
		Config: c, Store: s,
		TMDB: tmdb.New(c.TMDB.URL, key, c.TMDB.Language),
		MB:   musicbrainz.New(c.MusicBrainz.URL, c.MusicBrainz.CoverArtURL),
	}
	x.GnuDB = gnudb.New(c.GnuDB.URL, c.GnuDB.Email)
	appKey, userKey, err := c.AcoustID.Keys()
	if err != nil {
		return nil, err
	}
	if appKey != "" {
		x.AcoustID = &acoustid.Client{URL: c.AcoustID.URL, AppKey: appKey, UserKey: userKey}
	}
	if c.Identify.TheDiscDB != "" {
		x.Discs = &discdb.Client{URL: c.Identify.TheDiscDB}
	}
	if c.AI.Enabled {
		x.AI = &llm.Client{URL: c.AI.URL, Model: c.AI.Model}
	}
	return &Engine{Config: c, Store: s, ID: x, Art: fanart.New(c.Fanart.URL, fanartKey, c.TMDB.Language), MKV: &makemkv.Client{
		Command: c.MakeMKV.Command, MinLength: c.MakeMKV.MinLength,
		Stall: time.Duration(c.MakeMKV.StallMinutes) * time.Minute,
	}}, nil
}

const poll = 2 * time.Second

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
	if app, _, _ := c.AcoustID.Keys(); app != "" {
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
	worker.Go(func() {
		for ctx.Err() == nil {
			if e.step(ctx) {
				continue
			}
			select {
			case <-ripped:
				if !e.step(ctx) {
					return
				}
			default:
				sleep(ctx, poll)
			}
		}
	})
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
	for ctx.Err() == nil && e.step(ctx) {
	}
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
		sleep(ctx, poll)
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
			e.notify("error", "not enough space in %s: %d GB needed, %d GB free. Waiting.", e.Config.StagingDir, need>>30, free>>30)
			told = true
		}
		sleep(ctx, 30*time.Second)
		if m, err := drive.Status(dev); err == nil && m == drive.None {
			return false
		}
	}
	return false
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
		j.State, j.Error, j.Progress, j.Files = job.Failed, reason, "", nil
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
