package makemkv

import (
	"reflect"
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
	if got := d.Select(2); !reflect.DeepEqual(got, []int{0, 2, 3}) {
		t.Error(got)
	}
	if got := d.Select(3); got != nil {
		t.Error(got)
	}
	// Episodes on a DVD look the same but are not.
	d.Type = "DVD disc"
	if got := d.Select(2); got != nil {
		t.Error(got)
	}
}
