package version

import (
	"runtime/debug"
	"testing"
)

func TestFromBuild(t *testing.T) {
	for _, c := range []struct{ version, revision, number, commit string }{
		{"v0.2.0", "ff19d201b0a1", "0.2.0", "ff19d20"},
		{"v0.2.0", "", "0.2.0", ""}, // go install
		{"v0.0.0-20261226111839-ff19d201b0a1", "ff19d201b0a1", "0.0.0-20261226111839-ff19d201b0a1", ""},
		{"(devel)", "", "dev", ""},
	} {
		info := &debug.BuildInfo{Main: debug.Module{Version: c.version}}
		if c.revision != "" {
			info.Settings = []debug.BuildSetting{{Key: "vcs.revision", Value: c.revision}}
		}
		if n, r := fromBuild(info); n != c.number || r != c.commit {
			t.Errorf("%+v: %s %s", c, n, r)
		}
	}
}
