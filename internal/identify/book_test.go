package identify

import (
	"testing"

	"github.com/sstark/doener/internal/job"
)

func TestSoundsLikeBook(t *testing.T) {
	for _, c := range []struct {
		artist, title, genre string
		want                 bool
	}{
		{"Jane Doe", "Der Turm (Hörbuch)", "", true},
		{"Jane Doe", "Der Turm - Ungekürzte Lesung", "", true},
		{"Jane Doe gelesen von John Roe", "Der Turm", "", true},
		{"Jane Doe", "The Tower [Unabridged]", "", true},
		{"Jane Doe", "The Tower", "Audiobook", true},
		{"Jane Doe", "Der Turm", "Hoerspiel", true},
		{"Jane Doe", "The Tower", "Spoken Word", false},
		{"Duo", "Widespread by Night", "Rock", false},
		{"Audioslave", "Book of Songs", "Alternative", false},
	} {
		if got := soundsLikeBook(&job.CDText{Artist: c.artist, Title: c.title, Genre: c.genre}); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

func TestSplitReader(t *testing.T) {
	for in, want := range map[string][2]string{
		"Jane Doe read by John Roe":        {"Jane Doe", "John Roe"},
		"Jane Doe (gelesen von John Roe)":  {"Jane Doe", "John Roe"},
		"A & B, narrated by C":             {"A & B", "C"},
		"Read by John Roe":                 {"Read by John Roe", ""},
		"Jane Doe":                         {"Jane Doe", ""},
		"Jürgen Müller; Gelesen von Ä. Öz": {"Jürgen Müller", "Ä. Öz"},
	} {
		if a, b := splitReader(in); a != want[0] || b != want[1] {
			t.Errorf("%s: %q %q", in, a, b)
		}
	}
}
