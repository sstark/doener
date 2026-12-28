// Package golden compares the output of tests with files. After an intended change,
//
//	go test ./internal/cli ./internal/pulse -update
//
// writes the files anew (only packages that use this one know the flag). Look at the differences before you commit them.
package golden

import (
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var update = flag.Bool("update", false, "write the golden files instead of comparing with them")

// Check compares got with the file.
func Check(t *testing.T, path, got string) {
	t.Helper()
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s has changed. If that is intended, run the test with -update.\n--- got:\n%s--- want:\n%s", path, got, want)
	}
}
