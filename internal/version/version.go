// Package version knows which version of doener this is. The number is not part
// of the code: nix/package.nix has it, and the linker puts it here.
package version

import (
	"runtime/debug"
	"strings"
)

// Set with -ldflags "-X github.com/sstark/doener/internal/version.number=...".
var number, commit string

func init() {
	if number != "" {
		return
	}
	// Plain "go build" and "go install" know the tag or the commit.
	if info, ok := debug.ReadBuildInfo(); ok {
		number, commit = fromBuild(info)
	}
}

func fromBuild(info *debug.BuildInfo) (number, commit string) {
	number = strings.TrimPrefix(info.Main.Version, "v")
	if number == "" || number == "(devel)" {
		number = "dev"
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" {
			commit = s.Value[:min(7, len(s.Value))]
		}
	}
	if commit != "" && strings.Contains(number, commit) {
		commit = "" // between two tags, it is part of the number
	}
	return number, commit
}

// Number is the version without the commit, e.g. 0.1.0.
func Number() string { return number }

// String is the version for people, e.g. 0.1.0 (ff19d20).
func String() string {
	if commit == "" {
		return number
	}
	return number + " (" + commit + ")"
}
