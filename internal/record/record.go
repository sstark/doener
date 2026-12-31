// Package record keeps what doener got to see of each disc: the output of the
// tools and the answers of the services. It goes into a report, so that a problem
// can be understood, and later replayed, without the disc.
//
// A recording is a directory with one file for each kind of source. The session
// that writes it is part of the context, so that whoever runs a tool or asks a
// service can add to it. All methods work with nil, which records nothing.
// Failing to record never stops the real work.
package record

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Files of a recording. In .jsonl files each line is an object; "private" in it is
// only part of a report if the user wants that.
const (
	MakeMKV  = "makemkv.txt"    // what makemkvcon said, without progress
	Disc     = "disc.jsonl"     // what was decided before ripping; of a CD, its table of contents and CD-Text
	CD       = "cd.jsonl"       // how the tracks of a CD were read
	Pulse    = "pulse.jsonl"    // how the files grew, and read errors
	Probe    = "ffprobe.jsonl"  // tracks of the files
	HTTP     = "http.jsonl.gz"  // requests and answers of the services
	Identify = "identify.jsonl" // the job before each identification, and what came out
	Evidence = "evidence.jsonl" // what the AI got to judge a title by
	Tools    = "tools.jsonl"    // programs that failed
	Log      = "log.txt"
)

// maxFile ends the recording of one file. Normally they are far smaller.
const maxFile = 32 << 20

// Recorder manages the recordings of all jobs.
type Recorder struct {
	dir    string
	config string // without secrets
	redact *strings.Replacer

	mu       sync.Mutex
	sessions map[*Session]bool
}

// New records below stateDir. config is a text that describes the settings, and
// redact has pairs of what must not be written down and its replacement.
func New(stateDir, config string, redact []string) *Recorder {
	return &Recorder{dir: filepath.Join(stateDir, "records"), config: config, redact: strings.NewReplacer(redact...), sessions: map[*Session]bool{}}
}

// Dir is where the recording of a job is.
func Dir(stateDir, id string) string { return filepath.Join(stateDir, "records", id) }

// Session is one period of work on a job.
type Session struct {
	r    *Recorder
	id   string                   // "" until the job exists
	wait map[string]*bytes.Buffer // meanwhile
	size map[string]int64
	open map[string]*os.File
}

type key struct{}

// From returns the session of the context, or nil.
func From(ctx context.Context) *Session {
	s, _ := ctx.Value(key{}).(*Session)
	return s
}

// Start begins a recording for a disc that has no job yet. Nothing is saved
// before Bind is called.
func (r *Recorder) Start(ctx context.Context) (context.Context, *Session) {
	if r == nil {
		return ctx, nil
	}
	s := &Session{r: r, wait: map[string]*bytes.Buffer{}, size: map[string]int64{}, open: map[string]*os.File{}}
	r.mu.Lock()
	r.sessions[s] = true
	r.mu.Unlock()
	return context.WithValue(ctx, key{}, s), s
}

// Open continues the recording of a job.
func (r *Recorder) Open(ctx context.Context, id string) (context.Context, *Session) {
	ctx, s := r.Start(ctx)
	s.Bind(id)
	return ctx, s
}

// Bind saves the recording as that of a job, from now on directly.
func (s *Session) Bind(id string) {
	if s == nil {
		return
	}
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	if s.id != "" {
		return
	}
	s.id = id
	if err := os.MkdirAll(s.dir(), 0o700); err != nil {
		complain(err)
	}
	s.r.saveConfig(s.dir())
	for name, b := range s.wait {
		s.write(name, b.Bytes())
	}
	s.wait = nil
}

func (s *Session) dir() string { return filepath.Join(s.r.dir, s.id) }

// saveConfig adds the settings if they have changed since the last time.
func (r *Recorder) saveConfig(dir string) {
	text := r.redact.Replace(r.config)
	old, _ := filepath.Glob(filepath.Join(dir, "config-*.toml"))
	if len(old) > 0 {
		if b, err := os.ReadFile(old[len(old)-1]); err == nil && string(b) == text {
			return
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "config-"+time.Now().Format("20060102-150405")+".toml"), []byte(text), 0o600); err != nil {
		complain(err)
	}
}

// Close ends the session. Without a job, nothing is left of it.
func (s *Session) Close() {
	if s == nil {
		return
	}
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	delete(s.r.sessions, s)
	for _, f := range s.open {
		f.Close()
	}
	s.open, s.wait = nil, nil
}

// Text adds text to a file.
func (s *Session) Text(name, text string) {
	if s == nil {
		return
	}
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	s.add(name, []byte(s.r.redact.Replace(text)))
}

// Add adds a line with v, which must become a JSON object, and the time.
func (s *Session) Add(name string, v any) {
	if s == nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		complain(err)
		return
	}
	at := fmt.Sprintf(`{"at":%q`, time.Now().Format(time.RFC3339Nano))
	if len(b) > 2 {
		at += ","
	}
	s.Text(name, at+string(b[1:])+"\n")
}

// add expects that r.mu is held.
func (s *Session) add(name string, b []byte) {
	if strings.HasSuffix(name, ".gz") {
		// Files in this format may be joined, so they are complete at any time.
		var z bytes.Buffer
		w := gzip.NewWriter(&z)
		w.Write(b)
		w.Close()
		b = z.Bytes()
	}
	switch {
	case s.id != "":
		s.write(name, b)
	case s.wait != nil:
		if s.wait[name] == nil {
			s.wait[name] = &bytes.Buffer{}
		}
		if s.wait[name].Len() < maxFile {
			s.wait[name].Write(b)
		}
	}
}

func (s *Session) write(name string, b []byte) {
	if s.open == nil { // closed
		return
	}
	f, ok := s.open[name]
	if !ok {
		var err error
		if f, err = os.OpenFile(filepath.Join(s.dir(), name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
			complain(err)
			f = nil
		} else if st, err := f.Stat(); err == nil {
			s.size[name] = st.Size()
		}
		s.open[name] = f // also if it failed, to complain only once
	}
	if f == nil || s.size[name] >= maxFile {
		return
	}
	n, err := f.Write(b)
	s.size[name] += int64(n)
	if err != nil {
		complain(err)
		f.Close()
		s.open[name] = nil
	}
}

// complain doesn't use the log, because Write is called by it.
func complain(err error) { fmt.Fprintln(os.Stderr, "can't record for a report:", err) }

var jobID = regexp.MustCompile(`\b\d{6}-\d{4}(?:-\d+)?\b`)

// Write takes a line of the log. If it names jobs it belongs to them, otherwise to
// all that are being worked on.
func (r *Recorder) Write(line []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	text := []byte(r.redact.Replace(string(line)))
	ids := map[string]bool{}
	for _, id := range jobID.FindAllString(string(line), -1) {
		ids[id] = true
	}
	if len(ids) == 0 {
		for s := range r.sessions {
			s.add(Log, text)
		}
		return len(line), nil
	}
	for s := range r.sessions {
		if ids[s.id] {
			s.add(Log, text)
			delete(ids, s.id)
		}
	}
	for id := range ids {
		// Only if there is a recording
		if f, err := os.OpenFile(filepath.Join(r.dir, id, Log), os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			f.Write(text)
			f.Close()
		}
	}
	return len(line), nil
}

// Merge moves the recording of a job into that of another one, which got its files.
func (r *Recorder) Merge(id, into string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	from := filepath.Join(r.dir, id)
	if _, err := os.Stat(from); err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Join(r.dir, into), 0o700); err != nil {
		complain(err)
		return
	}
	if err := os.Rename(from, filepath.Join(r.dir, into, id)); err != nil {
		complain(err)
		return
	}
	for s := range r.sessions {
		if s.id == id {
			s.id = filepath.Join(into, id)
		}
	}
}
