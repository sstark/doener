package replay

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
)

// Report is the content of a file written by "doener report". It comes from
// somebody else, so nothing in it is trusted: it is never unpacked to the disk.
type Report struct {
	files map[string][]byte // without the directory that all are in
}

const (
	maxSize  = 1 << 30
	maxFiles = 1000
)

// Open reads a report.
func Open(name string) (*Report, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("%s is not a report: %w", name, err)
	}
	r := &Report{map[string][]byte{}}
	left := int64(maxSize)
	for t := tar.NewReader(z); ; {
		h, err := t.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if left -= h.Size; left < 0 || len(r.files) >= maxFiles {
			return nil, fmt.Errorf("%s is too large", name)
		}
		b, err := io.ReadAll(t)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if _, inside, ok := strings.Cut(h.Name, "/"); ok {
			r.files[path.Clean(inside)] = b
		}
	}
	if r.files["job.json"] == nil {
		return nil, errors.New(name + " is not a report of doener")
	}
	return r, nil
}

// recordings returns the directories with a recording. Besides the first one, there
// may be those of further attempts to get missing titles.
func (r *Report) recordings() []string {
	dirs := map[string]bool{".": true}
	for name := range r.files {
		dirs[path.Dir(name)] = true
	}
	return slices.Sorted(maps.Keys(dirs))
}
