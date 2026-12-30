package job

import "testing"

func TestParseLabel(t *testing.T) {
	for in, want := range map[string]Label{
		"THE_KNICK_S1_D2":         {"THE KNICK", 1, 2},
		"FRIENDS_S01D03":          {"FRIENDS", 1, 3},
		"TATORT_STAFFEL_2_DISC_1": {"TATORT", 2, 1},
		"BLADE_RUNNER_PAL":        {"BLADE RUNNER", 0, 0},
		"Sherlock: Season 3":      {"Sherlock", 3, 0},
		"DVD_VIDEO":               {},
		"BDROM":                   {},
		"12_MONKEYS":              {"12 MONKEYS", 0, 0},
		"DISTRICT_9":              {"DISTRICT 9", 0, 0},
		"SE7EN":                   {"SE7EN", 0, 0},
	} {
		if got := ParseLabel(in); got != want {
			t.Errorf("%s: %+v", in, got)
		}
	}
}

func TestName(t *testing.T) {
	knick := func(disc int) *Identity {
		return &Identity{Type: "tv", Title: "The Knick", Year: 2014, Season: 1, Disc: disc}
	}
	for _, c := range []struct {
		job  Job
		want string
	}{
		{Job{Kind: Video, Label: "THE_KNICK_S1_D2"}, "THE KNICK, season 1, disc 2"},
		{Job{Kind: Video, Label: "KNICK_S1_D2", DiscName: "The Knick Season 1 Disc 2"}, "The Knick, season 1, disc 2"},
		{Job{Kind: Video, Label: "KNICK_S1_D2", DiscName: "The Knick"}, "The Knick, season 1, disc 2"},
		{Job{Kind: Video, Label: "KNICK_S1_D2", DiscName: "The Knick Season 1 Disc 2", Identity: knick(2)}, "The Knick, season 1, disc 2"},
		{Job{Kind: Video, Label: "KNICK", Identity: knick(0)}, "The Knick, season 1"},
		{Job{Kind: Video, Label: "OCEANS_11", DiscName: "Ocean's 11"}, "Ocean's 11"}, // no season
		{Job{Kind: Video, Label: "DUNE_DISC_1"}, "DUNE_DISC_1"},
		{Job{Kind: Music, Label: "audio CD, 8 tracks", DiscName: "X - Season 1 Disc 2"}, "X - Season 1 Disc 2"},
		{Job{}, "unnamed disc"},
	} {
		if got := c.job.Name(); got != c.want {
			t.Errorf("%q instead of %q", got, c.want)
		}
	}
}
