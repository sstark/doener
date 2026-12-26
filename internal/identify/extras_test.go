package identify

import (
	"reflect"
	"testing"

	"github.com/sstark/doener/internal/job"
)

func TestExtras(t *testing.T) {
	for _, c := range []struct {
		label   string
		minutes []float64
		want    []int
	}{
		{"INCEPTION", []float64{148, 4, 5, 3}, []int{1, 2, 3}},
		{"BLADE_RUNNER", []float64{117, 112, 50}, []int{2}}, // two cuts
		{"THE_KNICK_S1_D1", []float64{150, 50, 50}, nil},
		{"SOMETHING", []float64{90, 45, 45}, nil}, // episodes and "play all"
		{"SOMETHING", []float64{45, 44, 46, 5}, nil},
		{"BONUS", []float64{50, 10}, nil},
	} {
		j := &job.Job{Label: c.label}
		for i, m := range c.minutes {
			j.Files = append(j.Files, job.File{Title: i, Seconds: m * 60})
		}
		if got := Extras(j); !reflect.DeepEqual(got, c.want) {
			t.Error(c.label, got)
		}
	}
}
