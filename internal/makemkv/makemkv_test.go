package makemkv

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestSplitFields(t *testing.T) {
	got := splitFields(`5010,0,1,"a, \"b\" \\ c","",x`)
	if want := []string{"5010", "0", "1", `a, "b" \ c`, "", "x"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}
}

func TestSelect(t *testing.T) {
	d := &Disc{Type: "Blu-ray disc", Titles: []Title{
		{ID: 0, Seconds: 7000, Segments: "1,2,3"}, {ID: 1, Seconds: 7000, Segments: "2,1,3"},
		{ID: 2, Seconds: 7000, Segments: "3,1-2", Comment: "FPL_MainFeature"}, {ID: 3, Seconds: 300, Segments: "9"},
	}}
	if got, _ := d.Select(2, nil); !reflect.DeepEqual(got, []int{0, 2, 3}) {
		t.Error(got)
	}
	if got, _ := d.Select(3, nil); got != nil {
		t.Error(got)
	}
	// Episodes on a DVD look the same but are not.
	d.Type = "DVD disc"
	if got, _ := d.Select(2, nil); got != nil {
		t.Error(got)
	}
}

func TestRepeats(t *testing.T) {
	d := &Disc{Type: "Blu-ray disc", Titles: []Title{
		{ID: 0, Seconds: 8000, Segments: "1-4"}, // the movie, whose pieces are titles too
		{ID: 1, Seconds: 4000, Segments: "1,2"}, {ID: 2, Seconds: 4000, Segments: "3,4"},
		{ID: 3, Seconds: 9500, Segments: "1-4,20,21"}, // the movie with extras cut in
		{ID: 4, Seconds: 900, Segments: "20"}, {ID: 5, Seconds: 600, Segments: "21"},
		{ID: 6, Seconds: 1500, Segments: "20,21"},    // play all
		{ID: 7, Seconds: 1700, Segments: "20,21,22"}, // has something of its own
	}}
	// 4 is just 60% of 6.
	if got := d.Repeats(); !reflect.DeepEqual(got, []int{6}) {
		t.Error(got)
	}
	d.Type = "DVD disc"
	if got := d.Repeats(); got != nil {
		t.Error(got)
	}
}

func TestDrives(t *testing.T) {
	d := &Disc{}
	d.set("DRV", splitFields(`1,2,999,12,"BD-RE X","FILM","/dev/sr0"`))
	d.set("DRV", splitFields(`2,256,999,0,"","",""`))
	if len(d.Sources) != 1 || d.Sources["/dev/sr0"] != "disc:1" {
		t.Error(d.Sources)
	}
}

// load reads the output of MakeMKV for a real disc. All but inception.txt are
// shortened from https://github.com/TheDiscDb/data (MIT license).
func load(t *testing.T, name string) *Disc {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	d := &Disc{}
	for line := range strings.Lines(string(b)) {
		kind, rest, _ := strings.Cut(strings.TrimSpace(line), ":")
		d.set(kind, splitFields(rest))
	}
	return d
}

func find(t *testing.T, d *Disc, source string) int {
	t.Helper()
	i := slices.IndexFunc(d.Titles, func(t Title) bool { return t.Source == source })
	if i < 0 {
		t.Fatal("no title", source)
	}
	return d.Titles[i].ID
}

func TestFakePlaylists(t *testing.T) {
	d := load(t, "john-wick-2.txt")
	if n := d.Shuffled(); n != 321 {
		t.Error(n)
	}
	movie := find(t, d, "00440.mpls")
	length := d.Titles[slices.IndexFunc(d.Titles, func(t Title) bool { return t.ID == movie })].Seconds
	long := func(ids []int) (n int) {
		for _, x := range d.Titles {
			if x.Seconds == length && slices.Contains(ids, x.ID) {
				n++
			}
		}
		return n
	}
	if got, guessed := d.Select(3, nil); slices.Contains(got, movie) || guessed != 321 || long(got) != 3 {
		t.Error(got, guessed)
	}
	if got, guessed := d.Select(3, []int{movie}); !slices.Contains(got, movie) || guessed != 0 || long(got) != 1 {
		t.Error(got, guessed)
	}
}

// Two episodes come in two variants each, whose pieces are all titles as well.
func TestVariants(t *testing.T) {
	d := load(t, "doctor-who-17.txt")
	got := d.Repeats()
	for _, s := range []string{"00178.mpls", "00179.mpls", "00182.mpls", "00183.mpls", "00184.mpls", "00185.mpls"} {
		if slices.Contains(got, find(t, d, s)) {
			t.Error(s, "is left out")
		}
	}
}

func TestInception(t *testing.T) {
	d := load(t, "inception.txt")
	// 1 is the movie with the clips cut in, 16 the movie, 17 to 29 the clips again.
	want := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 30}
	if got, _ := d.Select(3, nil); len(d.Titles) != 31 || !reflect.DeepEqual(got, want) {
		t.Error(len(d.Titles), got)
	}
	if got := d.WithClips(); !reflect.DeepEqual(got, []int{1}) {
		t.Error(got)
	}
}
