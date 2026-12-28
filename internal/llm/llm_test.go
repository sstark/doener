package llm

import (
	"strings"
	"testing"
)

func TestWithoutLoops(t *testing.T) {
	for in, want := range map[string]string{
		"Nein, nicht Lady!\n\n" + strings.Repeat("The\n", 200): "Nein, nicht Lady!\n",
		"Nein!\nNein!\nLos.": "Nein!\nNein!\nLos.\n", // real dialogue
		" - ":                "-\n",
		"":                   "",
	} {
		if got := withoutLoops(in); got != want {
			t.Errorf("%.30q: want %q, got %q", in, want, got)
		}
	}
}
