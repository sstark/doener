package library

import "testing"

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"Alien: Resurrection": "Alien - Resurrection", "AC/DC": "AC-DC", "../../etc": "-..-etc", "..": "Unknown",
		"Who?": "Who", "Mr. ": "Mr", "a\x00b": "ab", "3 ½ Stunden": "3 ½ Stunden",
	} {
		if got := Clean(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
