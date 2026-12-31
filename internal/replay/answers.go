package replay

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sstark/doener/internal/acoustid"
	"github.com/sstark/doener/internal/record"
)

type exchange struct {
	At time.Time `json:"at"`
	record.Exchange
}

// key tells requests apart. The host may be replaced, and keys are.
func (x *exchange) key() string {
	u, err := url.Parse(x.URL)
	if err != nil {
		return x.URL
	}
	q := u.Query()
	for _, p := range record.SecretParams {
		q.Del(p)
	}
	body := x.Body
	if x.BodyHash != "" {
		body = x.BodyHash
	}
	return x.Method + " " + u.Path + "?" + q.Encode() + "\n" + body
}

// reading is a question to the AI to read a picture. Its answer is private, so
// that it may be missing.
func (x *exchange) reading() bool {
	return x.Response == "" && x.Bytes > 0 || x.Private != nil && x.Private.Response != ""
}

// seen is a line of record.Evidence.
type seen struct {
	At         time.Time             `json:"at"`
	File       string                `json:"file"`
	Characters int                   `json:"characters"`
	Pictures   int                   `json:"pictures"`
	Sound      *acoustid.Fingerprint `json:"sound"`
	Error      string                `json:"error"`
	Private    *struct {
		Dialogue string `json:"dialogue"`
	} `json:"private"`
}

// answers stand in for the services and the files of the disc.
type answers struct {
	to     time.Time
	live   bool
	cancel context.CancelFunc

	known map[string][]*exchange
	ai    []*exchange // that belong to this identification, in order
	files []seen

	mu       sync.Mutex
	asked    int // how often the AI was
	withheld bool
	missing  []string
	notes    []string
}

// newAnswers returns a context in which all requests are answered from the
// recording. It ends if something is missing, as the result would mean nothing.
func newAnswers(ctx context.Context, all []exchange, files []seen, from, to time.Time, live bool) (context.Context, *answers) {
	a := &answers{to: to, live: live, known: map[string][]*exchange{}, files: files}
	for i := range all {
		x := &all[i]
		k := x.key()
		a.known[k] = append(a.known[k], x)
		if x.BodyHash != "" && !x.reading() && x.Status == 200 && x.At.After(from) && !x.At.After(to) {
			a.ai = append(a.ai, x)
		}
	}
	ctx, a.cancel = context.WithCancel(ctx)
	return record.WithAnswers(ctx, a.answer), a
}

var errMissing = errors.New("not in the recording")

// miss expects that mu is held.
func (a *answers) miss(what string) error {
	if !slices.Contains(a.missing, what) {
		a.missing = append(a.missing, what)
	}
	a.cancel()
	return errMissing
}

func (a *answers) note(text string) {
	if !slices.Contains(a.notes, text) {
		a.notes = append(a.notes, text)
	}
}

// at returns the last of these before the end, because earlier ones may have been
// failed attempts, or else the first one after it.
func at[T any](all []T, end time.Time, when func(T) time.Time) (v T, ok bool) {
	for _, x := range all {
		if ok && when(x).After(end) {
			break
		}
		v, ok = x, true
	}
	return v, ok
}

func (a *answers) answer(r record.Exchange) (*record.Exchange, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	x := &exchange{Exchange: r}
	n := a.asked
	if x.BodyHash != "" {
		a.asked++
	}
	if found, ok := at(a.known[x.key()], a.to, func(x *exchange) time.Time { return x.At }); ok {
		return &found.Exchange, nil
	}
	if x.BodyHash != "" && (!a.live || a.withheld) {
		// Without the subtitles or pictures, the question can't be the same.
		if n < len(a.ai) {
			why := "the question is another one now"
			if a.withheld {
				why = "subtitles or pictures are not in the report"
			}
			a.note("the answers of the AI are taken in the recorded order, because " + why)
			return &a.ai[n].Exchange, nil
		}
		return nil, a.miss("another question to the AI")
	}
	if a.live {
		a.note("asked live: " + short(r))
		return nil, nil
	}
	return nil, a.miss(short(r))
}

func short(r record.Exchange) string {
	s := r.Method + " " + r.URL
	if r.Body != "" {
		s += " " + r.Body
	}
	if t := []rune(s); len(t) > 300 {
		s = string(t[:300]) + "..."
	}
	return s
}

func (a *answers) file(path string, sound bool) (seen, bool) {
	name := filepath.Base(path)
	return at(slices.DeleteFunc(slices.Clone(a.files), func(s seen) bool { return s.File != name || (s.Sound != nil) != sound }), a.to,
		func(s seen) time.Time { return s.At })
}

// evidence is what the AI got to see of a title.
func (a *answers) evidence(_ context.Context, name string) (dialogue string, pictures [][]byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.file(name, false)
	if !ok {
		a.miss("subtitles or pictures of " + name)
		return "", nil
	}
	if s.Private != nil {
		dialogue = s.Private.Dialogue
	}
	if s.Characters > 0 && dialogue == "" {
		a.withheld = true
		dialogue = "(" + strings.Repeat("?", 200) + ")"
	}
	for i := range min(s.Pictures, 100) {
		a.withheld = true
		pictures = append(pictures, fmt.Append(nil, i))
	}
	return dialogue, pictures
}

// sound is the fingerprint of a track.
func (a *answers) sound(name string) (fp acoustid.Fingerprint, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.file(name, true)
	switch {
	case !ok:
		return fp, a.miss("the sound of " + filepath.Base(name))
	case s.Error != "":
		return fp, errors.New(s.Error)
	}
	return *s.Sound, nil
}
