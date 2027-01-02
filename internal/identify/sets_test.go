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

func TestLabelDisc(t *testing.T) {
	for _, c := range []struct {
		label, album string
		want         int
	}{
		{"RUMO_CD2", "Walter Moers - Rumo und die Wunder im Dunkeln", 2},
		{"SCHRECKSENM__CD1", "Walter Moers - Der Schrecksenmeister", 1},
		{"MOERS_CD_3", "Walter Moers - Rumo", 3},
		{"ES_CD2", "Stephen King - Es", 2},
		{"MP3_CD2", "Walter Moers - Rumo", 0},
		{"DIE_HITS_CD2", "Walter Moers - Rumo und die Wunder im Dunkeln", 0},
		{"CD2", "Walter Moers - Rumo", 0},
		{"RUMO", "Walter Moers - Rumo", 0},
	} {
		if got := LabelDisc(c.label, c.album); got != c.want {
			t.Errorf("%s: %d", c.label, got)
		}
	}
}
