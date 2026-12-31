package record

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Packed is a file in a report.
type Packed struct {
	Name    string
	Size    int
	Private int // how many entries had something private that was left out
}

// Pack writes a tar.gz with the recording in dir, which may be missing, and further
// files. Everything is below a directory with the name top.
func Pack(w io.Writer, top, dir string, more map[string]string, private bool) (list []Packed, err error) {
	z := gzip.NewWriter(w)
	t := tar.NewWriter(z)
	add := func(name string, b []byte, left int) error {
		if err := t.WriteHeader(&tar.Header{Name: top + "/" + name, Mode: 0o644, Size: int64(len(b)), ModTime: time.Now()}); err != nil {
			return err
		}
		_, err := t.Write(b)
		list = append(list, Packed{name, len(b), left})
		return err
	}
	for name, text := range more {
		if err := add(name, []byte(text), 0); err != nil {
			return nil, err
		}
	}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		name, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if n, ok := strings.CutSuffix(name, ".gz"); ok {
			name, b = n, unzip(b)
		}
		left := 0
		if strings.HasSuffix(name, ".jsonl") && !private {
			b, left = withoutPrivate(b)
		}
		return add(name, b, left)
	})
	if err = errors.Join(err, t.Close(), z.Close()); err != nil {
		return nil, err
	}
	slices.SortFunc(list, func(a, b Packed) int { return cmp.Compare(a.Name, b.Name) })
	return list, nil
}

// unzip returns what can be read. The end may be missing after a crash.
func unzip(b []byte) []byte {
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	out, _ := io.ReadAll(r)
	return out
}

// withoutPrivate removes the private part of each line. Lines that can't be
// understood are left out, as nobody knows what is in them.
func withoutPrivate(b []byte) (out []byte, left int) {
	r := bufio.NewReader(bytes.NewReader(b))
	for {
		line, err := r.ReadBytes('\n')
		var m map[string]json.RawMessage
		if json.Unmarshal(line, &m) == nil {
			if _, ok := m["private"]; ok {
				left++
				delete(m, "private")
				line, _ = json.Marshal(m)
				line = append(line, '\n')
			}
			out = append(out, line...)
		}
		if err != nil {
			return out, left
		}
	}
}

// Read returns the lines of a .jsonl file in a recording. A missing file has none, and
// lines that can't be understood are left out.
func Read[T any](dir, name string) (out []T) {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil
	}
	if strings.HasSuffix(name, ".gz") {
		b = unzip(b)
	}
	return Decode[T](b)
}

// Decode does the same with the content of a file.
func Decode[T any](b []byte) (out []T) {
	for line := range bytes.Lines(b) {
		var v T
		if json.Unmarshal(line, &v) == nil {
			out = append(out, v)
		}
	}
	return out
}
