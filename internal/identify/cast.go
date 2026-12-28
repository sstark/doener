package identify

import (
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/sstark/doener/internal/tmdb"
)

// cast knows who is in the credits of which episode, according to TMDB. The rest
// of the crew is ignored: TMDB has more than a hundred of them for some episodes
// and only a few for others, so any credits would look like the former.
type cast struct {
	episodes []int
	roles    map[string]map[int]string // by name and episode
}

func newCast(eps []tmdb.Episode) cast {
	c := cast{roles: map[string]map[int]string{}}
	for _, e := range eps {
		c.episodes = append(c.episodes, e.Number)
		add := func(p tmdb.Person, role string) {
			if c.roles[p.Name] == nil {
				c.roles[p.Name] = map[int]string{}
			}
			if c.roles[p.Name][e.Number] == "" {
				c.roles[p.Name][e.Number] = role
			}
		}
		for _, p := range e.Crew {
			switch p.Job {
			case "Director":
				add(p, "director")
			case "Writer", "Teleplay", "Story", "Screenplay":
				add(p, "writer")
			}
		}
		for _, p := range e.Guests {
			add(p, "guest star")
		}
	}
	return c
}

// weight tells how much a name says. Somebody in every episode says nothing.
func (c cast) weight(name string) float64 {
	return min(nameWeight, math.Log(float64(len(c.episodes))/float64(len(c.roles[name]))))
}

// covers reports whether TMDB knows about as many people for an episode as for
// the others. If not, the credits always seem to fit another one better.
func (c cast) covers(episode int) bool {
	count := map[int]int{}
	for _, in := range c.roles {
		for e := range in {
			count[e]++
		}
	}
	var all []int
	for _, e := range c.episodes {
		all = append(all, count[e])
	}
	slices.Sort(all)
	return count[episode] > 0 && count[episode]*3 >= all[len(all)/2]
}

// find returns the known people in a text that was read by the AI.
func (c cast) find(text string) (names []string) {
	var lines [][]string
	for l := range strings.Lines(text) {
		lines = append(lines, strings.Fields(fold(l, false)))
	}
	for _, name := range slices.Sorted(maps.Keys(c.roles)) {
		want := strings.Fields(fold(name, false))
		if slices.ContainsFunc(lines, func(l []string) bool { return hasName(l, want) }) {
			names = append(names, name)
		}
	}
	return names
}

// hasName looks for a name in the words of a line. In long names, a misread
// letter or two don't matter.
func hasName(line, name []string) bool {
	want := []rune(strings.Join(name, ""))
	if len(want) == 0 {
		return false
	}
	if len(name) == 1 { // could be a part of any other name
		return slices.Equal(line, name)
	}
	for n := max(1, len(name)-1); n <= len(name)+1; n++ {
		for i := 0; i+n <= len(line); i++ {
			if distance([]rune(strings.Join(line[i:i+n], "")), want) <= len(want)/8 {
				return true
			}
		}
	}
	return false
}

// distance is the number of letters to change, add or remove.
func distance(a, b []rune) int {
	row := make([]int, len(b)+1)
	for i := range row {
		row[i] = i
	}
	for i, r := range a {
		diagonal := row[0]
		row[0] = i + 1
		for k, s := range b {
			change := diagonal
			if r != s {
				change++
			}
			diagonal = row[k+1]
			row[k+1] = min(change, row[k]+1, row[k+1]+1)
		}
	}
	return row[len(b)]
}
