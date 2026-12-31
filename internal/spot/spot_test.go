package spot

import (
	"math"
	"testing"
)

func TestVideo(t *testing.T) {
	const size = 47_700_000_000
	bluray := func(size int64) Disc { return Disc{Bluray: true, DiscSize: size} }
	dvd := Disc{DiscSize: 6_000_000_000, FirstLayer: 3_100_000_000}
	parallel := Disc{DiscSize: 6_000_000_000, FirstLayer: 3_100_000_000, Parallel: true}
	unknown := Disc{DiscSize: 6_000_000_000}
	for name, c := range map[string]struct {
		disc     Disc
		pos      int64
		from, to float64 // mm from the centre, without tolerance
	}{
		"start":                       {bluray(size), 0, 24, 24},
		"one flaw, seen from layer 1": {bluray(size), 14_150_000_000, 46.4, 46.4},
		"and from layer 2":            {bluray(size), 34_550_000_000, 45.2, 48},
		"end of a full Blu-ray":       {bluray(25_000_000_000), 25_000_000_000, 58, 58},
		"end of a full UHD":           {bluray(100_000_000_000), 99_999_999_999, 58, 58},
		"end of a DVD":                {Disc{DiscSize: 4_700_000_000}, 4_699_999_999, 58, 58},
		"end of a DVD with 2 layers":  {Disc{DiscSize: 8_540_000_000}, 8_539_999_999, 24, 24},

		"DVD, first layer":                 {dvd, 1_000_000_000, 35.1, 35.1},
		"DVD, second layer, same radius":   {dvd, 5_200_000_000, 35.1, 35.1},
		"DVD, where the layer ends":        {dvd, 3_100_000_000, 51, 51},
		"DVD, second layer from inside":    {parallel, 3_100_000_000, 24, 24},
		"DVD, that at the same radius":     {parallel, 4_100_000_000, 35.1, 35.1},
		"layers unknown, first half":       {unknown, 1_000_000_000, 35.1, 35.1},
		"layers unknown, end":              {unknown, 5_999_999_999, 24, 47.5},
		"layers unknown, maybe on the end": {unknown, 3_500_000_000, 47, 53.5},
		"small, but with 2 layers":         {Disc{DiscSize: 4_000_000_000, FirstLayer: 2_000_000_000}, 3_999_999_999, 24, 24},
	} {
		r := c.disc.Video(c.pos)
		from, to := r.From+Tolerance-c.from, r.To-Tolerance-c.to
		if math.Abs(from) > 0.3 || math.Abs(to) > 0.3 {
			t.Errorf("%s: %.1f–%.1f instead of %.1f–%.1f", name, r.From+Tolerance, r.To-Tolerance, c.from, c.to)
		}
	}
}

// These numbers are not calculated. They were really measured, by hand: a spot was
// painted on the shiny side of a DVD with a marker, and its distance from the edge of
// the disc was measured with a ruler. Then contrib/spotscan.go looked for the sectors
// that a drive couldn't read any more. The spot is there twice, once for each layer.
func TestMeasured(t *testing.T) {
	const sector = 2048
	dvd := Disc{DiscSize: 4049844 * sector, FirstLayer: 2051104 * sector}
	for name, c := range map[string]struct {
		disc     Disc
		from, to int64   // sectors
		measured float64 // mm from the outer edge to the middle of the mark
	}{
		"DVD, first layer":            {dvd, 1007000, 1125750, 15},
		"DVD, same mark, other layer": {dvd, 2983000, 3094625, 15},
	} {
		a, b := c.disc.Video(c.from*sector), c.disc.Video(c.to*sector)
		if got := edge - (a.From+a.To+b.From+b.To)/4; math.Abs(got-c.measured) > 0.5 {
			t.Errorf("%s: %.1f instead of %.1f mm", name, got, c.measured)
		}
	}
}

// This was really measured by hand, too: three spots were painted on an audio CD with a
// marker, and measured with a ruler. The sectors are those where contrib/spotscan.go
// found errors after that.
//
// The marks are only where they should be with 1.2 m/s, not with 1.3. The end
// of its recorded area was measured 5 mm from the edge, that would even be 1.15 m/s.
func TestMeasuredCD(t *testing.T) {
	const length, pregap = 307165 + 150, 150
	for _, c := range []struct {
		from, to int     // sectors
		measured float64 // mm from the outer edge to the middle of the mark
	}{
		{14625, 33000, 31},
		{123937, 140813, 18.5},
		{232312, 254438, 9},
	} {
		middle := (c.from+c.to)/2 + pregap
		r := CD(length, middle, middle)
		if at := edge - c.measured; at < r.From+Tolerance-0.5 || at > r.To-Tolerance+0.5 {
			t.Errorf("%.1f mm: not in %.1f–%.1f", c.measured, edge-r.To+Tolerance, edge-r.From-Tolerance)
		}
	}
}

// Whatever the first layer has, the range without knowing it contains the position.
func TestUnknownLayers(t *testing.T) {
	for _, c := range []struct {
		bluray   bool
		capacity int64
		size     int64
	}{{false, 4_270_000_000, 4_800_000_000}, {false, 4_270_000_000, 7_000_000_000}, {true, 25_030_000_000, 40_000_000_000}, {true, 33_400_000_000, 60_000_000_000}} {
		unknown := Disc{Bluray: c.bluray, DiscSize: c.size}
		for i := range int64(21) {
			known := unknown
			known.FirstLayer = c.size/2 + (c.capacity-c.size/2)*i/20
			for n := range int64(200) {
				pos := c.size * n / 200
				if u, k := unknown.Video(pos), known.Video(pos); k.From < u.From-1e-6 || k.To > u.To+1e-6 {
					t.Fatal(known, pos, k, u)
				}
			}
		}
	}
}

func TestCD(t *testing.T) {
	for _, c := range []struct {
		length, from, to int
		want             Ring
	}{
		{80 * 60 * 75, 0, 80 * 60 * 75, Ring{24, 59}},
		{20 * 60 * 75, 0, 20 * 60 * 75, Ring{24, 39.5}}, // fits on a small one
	} {
		got := CD(c.length, c.from, c.to)
		if d := got.To - c.want.To; got.From != c.want.From || d < -0.5 || d > 0.5 {
			t.Error(got, c.want)
		}
	}
}

func TestDescribe(t *testing.T) {
	for want, rings := range map[string][]Ring{
		"": nil,
		"look for dirt or scratches 12–15 mm from the outer edge":                            {{45.3, 47.3}, {45.6, 47.6}},
		"look for dirt or scratches 16–19 mm from the hole and 12–15 mm from the outer edge": {{45.3, 47.6}, {24, 26}},
		"look for dirt or scratches everywhere":                                              {{24, 25}, {30, 31}, {40, 41}, {50, 51}},
	} {
		if got := Describe(rings); got != want {
			t.Errorf("%q", got)
		}
	}
}
