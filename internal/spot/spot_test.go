package spot

import "testing"

func TestVideo(t *testing.T) {
	const size = 47_700_000_000
	for name, c := range map[string]struct {
		bluray    bool
		size, pos int64
		want      float64 // mm from the centre
	}{
		"start":                       {true, size, 0, 24},
		"one flaw, seen from layer 1": {true, size, 14_150_000_000, 46.4},
		"and from layer 2":            {true, size, 34_550_000_000, 46.6},
		"end of a full Blu-ray":       {true, 25_000_000_000, 25_000_000_000, 58},
		"end of a full UHD":           {true, 100_000_000_000, 99_999_999_999, 58},
		"end of a DVD":                {false, 4_700_000_000, 4_699_999_999, 58},
		"end of a DVD with 2 layers":  {false, 8_540_000_000, 8_539_999_999, 24},
	} {
		r := Video(c.bluray, c.size, c.pos)
		if got := (r.From + r.To) / 2; got < c.want-0.3 || got > c.want+0.3 {
			t.Errorf("%s: %.1f instead of %.1f", name, got, c.want)
		}
	}
}

func TestCD(t *testing.T) {
	for _, c := range []struct {
		length, from, to int
		want             Ring
	}{
		{80 * 60 * 75, 0, 80 * 60 * 75, Ring{24, 59}},
		{20 * 60 * 75, 0, 20 * 60 * 75, Ring{24, 38.7}}, // fits on a small one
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
