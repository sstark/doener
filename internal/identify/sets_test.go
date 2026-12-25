package identify

import "testing"

func TestSplitDisc(t *testing.T) {
	for in, want := range map[string]struct {
		name        string
		disc, discs int
	}{
		"The Wall (Disc 1)":        {"The Wall", 1, 0},
		"The Wall [CD 2 of 2]":     {"The Wall", 2, 2},
		"The Wall - CD2":           {"The Wall", 2, 0},
		"The Wall, Disc 1/2":       {"The Wall", 1, 2},
		"The Wall (CD 2 von 3)":    {"The Wall", 2, 3},
		"1962-1966 (Disc 2: Blue)": {"1962-1966", 2, 0},
		"The Wall":                 {"The Wall", 0, 0},
		"Disc 1":                   {"Disc 1", 0, 0},
		"Volume 2":                 {"Volume 2", 0, 0},
		"Disco 3":                  {"Disco 3", 0, 0},
		"ABCD 2":                   {"ABCD 2", 0, 0},
	} {
		if n, d, ds := splitDisc(in); n != want.name || d != want.disc || ds != want.discs {
			t.Errorf("%s: %q %d %d", in, n, d, ds)
		}
	}
}
