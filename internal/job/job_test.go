package job

import "testing"

func TestEpisodes(t *testing.T) {
	for _, c := range []struct {
		items    [][]int
		inSeason int
		want     string
	}{
		{[][]int{{2}, {1}, {3, 4}}, 10, "episodes 1–4 of 10"},
		{[][]int{{5}}, 10, "episode 5 of 10"},
		{[][]int{{1}, {3}, {4}, {4}}, 0, "episodes 1, 3–4"},
		{[][]int{{62}, {63}}, 20, "episodes 62–63"}, // numbered across seasons
		{nil, 10, ""},
	} {
		id := &Identity{Type: "tv", InSeason: c.inSeason, Items: map[int]Item{99: {Role: RoleExtra}}}
		for n, e := range c.items {
			id.Items[n] = Item{Role: RoleEpisode, Episodes: e}
		}
		if got := id.Episodes(); got != c.want {
			t.Errorf("%q instead of %q", got, c.want)
		}
	}
	if s := (*Identity)(nil).Episodes(); s != "" {
		t.Error(s)
	}
}
