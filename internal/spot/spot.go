// Package spot tells where on a disc to look for dirt or scratches.
//
// Discs are written in a spiral with constant density, so the area up to a
// position is proportional to the amount of data before it.
package spot

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
)

// Ring is a part of the disc, in mm from its centre.
type Ring struct{ From, To float64 }

const (
	hole = 7.5 // radius of the hole
	edge = 60. // radius of the disc
	last = 58. // where data ends at the latest
	// How exact this is: the standards allow some tolerance, and dirt on the
	// surface is wider than what it hides, because the laser isn't focused there.
	tolerance = 1.
)

// Video returns where pos is on a DVD or Blu-ray disc with size bytes.
func Video(bluray bool, size, pos int64) Ring {
	const first = 24.
	layer, layers := 4.7e9, 1. // capacity, for one layer
	switch s := float64(size); {
	case bluray && s > 2*33.4e9:
		layer, layers = 33.4e9, 3
	case bluray && s > 2*25.03e9:
		layer, layers = 33.4e9, 2
	case bluray && s > 25.03e9:
		layer, layers = 25.03e9, 2
	case bluray:
		layer = 25.03e9
	case s > 4.71e9:
		layer, layers = 4.27e9, 2
	}
	// Where one layer ends and the next begins is not known. It is between an even
	// distribution and a full first layer.
	used := layer
	if layers > 1 {
		used = (float64(size)/layers + layer) / 2
	}
	n, rest := math.Modf(float64(pos) / used)
	at := rest * used
	if int(n)%2 == 1 { // the second layer is read from the outside in
		at = used - at
	}
	r := math.Sqrt(first*first + min(1, max(0, at/layer))*(last*last-first*first))
	return Ring{r - tolerance, r + tolerance}
}

// CD returns where the sectors of a CD are whose program has the given length.
func CD(length, from, to int) Ring {
	const (
		first = 25.
		// 1.3 m/s, with 1.6 µm from track to track. 1.2 to 1.4 m/s are allowed.
		area = 1300 * 0.0016 / math.Pi / 75
	)
	// Long CDs are written more densely.
	perSector := min(area, (last*last-first*first)/float64(max(1, length)))
	radius := func(sector int) float64 { return math.Sqrt(first*first + float64(max(0, sector))*perSector) }
	return Ring{radius(from) - tolerance, radius(to) + tolerance}
}

// Describe says where the rings are, in a way that can be measured with a ruler.
func Describe(rings []Ring) string {
	rings = slices.Clone(rings)
	slices.SortFunc(rings, func(a, b Ring) int { return cmp.Compare(a.From, b.From) })
	var merged []Ring
	for _, r := range rings {
		if n := len(merged); n > 0 && r.From <= merged[n-1].To+1 {
			merged[n-1].To = max(merged[n-1].To, r.To)
			continue
		}
		merged = append(merged, r)
	}
	var out []string
	for _, r := range merged {
		// Small discs have another edge, but the same hole.
		const small = 38
		if r.From+r.To > 2*small {
			out = append(out, fmt.Sprintf("%.0f–%.0f mm from the outer edge", math.Floor(max(0, edge-r.To)), math.Ceil(edge-r.From)))
		} else {
			out = append(out, fmt.Sprintf("%.0f–%.0f mm from the hole", math.Floor(r.From-hole), math.Ceil(r.To-hole)))
		}
	}
	switch n := len(out); {
	case n == 0:
		return ""
	case n > 3:
		return "look for dirt or scratches everywhere"
	case n > 1:
		return "look for dirt or scratches " + strings.Join(out[:n-1], ", ") + " and " + out[n-1]
	}
	return "look for dirt or scratches " + out[0]
}
