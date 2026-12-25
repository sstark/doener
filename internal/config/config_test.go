package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaults(t *testing.T) {
	c, err := Load("/nonexistent", false)
	if err != nil || c.MakeMKV.Command != "makemkvcon" || c.StagingDir == "" {
		t.Error(c, err)
	}
}

func TestStagingInLibrary(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(dir+"/share", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir+"/share", dir+"/link"); err != nil {
		t.Fatal(err)
	}
	for _, staging := range []string{"/share", "/share/new/work", "/link/work"} {
		path := filepath.Join(dir, "c.toml")
		os.WriteFile(path, []byte("staging_dir = '"+dir+staging+"'\n[library]\nmovies = '"+dir+"/share'\n"), 0o600)
		if _, err := Load(path, true); err == nil {
			t.Error("accepted", staging)
		}
	}
}
