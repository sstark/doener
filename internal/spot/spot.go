// Package spot tells where on a disc to look for dirt or scratches.
//
// Discs are written in a spiral with constant density, so the area up to a
// position is proportional to the amount of data before it.
//
// # Where the numbers come from
//
// They are nominal values of the standards. ECMA-130 (CD) and ECMA-267 (DVD) are free
// at https://ecma-international.org. They give diameters, here are radii. They
// were compared with marks on a real DVD and a real CD, see TestMeasured: with the
// right speed for the CD, all were less than 0.5 mm off. No Blu-ray was measured yet.
//
//	hole  7.5 mm        ECMA-130 8.2, ECMA-267 10.1: 15.0 mm wide, up to 0.15 more
//	edge  60 mm         ECMA-267 10.1: 120 mm ± 0.3
//	first 25 mm, CD     ECMA-130 8.6, d7: 50 mm, up to 0.4 less
//	first 24 mm, DVD    ECMA-267 10.6, d8: 48 mm, up to 0.4 less
//	last  58 mm         ECMA-130 8.6, d8, and ECMA-267 10.6, d9: 116 mm at most
//	1.6 µm, CD          ECMA-130 11.3: ± 0.1
//	1.2–1.4 m/s, CD     ECMA-130 11.4
//	75 sectors/s, CD    the definition of a sector of audio
//	4.7 GB, DVD         ECMA-267 7: the nominal capacity with one layer
//	4.27 GB, DVD        with two layers, for each. ECMA-267 7 says 8.5 for both.
//	25.03, 33.4 GB      Blu-ray and UHD, for each layer
//
// The capacities of a DVD also follow from the area between first and last, the
// track pitch of 0.74 µm (10.6.2), the channel bits of 133.3 or 146.7 nm (10.6.4) and
// 38688 of them in a sector: 4.70 and 4.27 GB.
//
// The specification of Blu-ray isn't public. That its data is also between 24 and
// 58 mm is only known from patents, and the capacities are commonly cited ones.
//
// # What is only guessed
//
//   - The tolerance of 1 mm.
//   - That Blu-rays with 3 layers have the same amount on the first two.
//
// Where the first layer of a disc ends is not guessed: the drive tells, for DVDs also
// if the second one is read from the inside out like the first (PTP, ECMA-267 10.6.3
// and 26.5.1). If it doesn't, e.g. with 3 layers, it is between an even distribution and
// a full first layer, and the result covers all of that: 3 mm for a Blu-ray with
// 47.7 GB, but more than 20 mm at the end of a disc that is only a bit too big for one
// layer. Then it is also assumed that the second layer is read from the outside in.
//
// How fast a CD was recorded isn't known either, so the result covers all that is
// allowed. For the end of 60 minutes that is 3 mm. The measured one had 1.2 m/s.
//
// contrib/spotscan.go checks all this with marks painted on a real disc.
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
	// Tolerance is how exact this is, only a guess: the standards allow some deviation,
	// and dirt on the surface is wider than what it hides, because the laser isn't
	// focused there.
	Tolerance = 1.
)

// Disc is a DVD or Blu-ray disc.
type Disc struct {
	Bluray   bool
	DiscSize int64 // in bytes
	// How much is on the first layer, or 0 if that isn't known, or if there is only one.
	FirstLayer int64 `json:",omitempty"`
	// The second layer is read from the inside out, too. Only if FirstLayer is known.
	Parallel bool `json:",omitempty"`
}

// Video returns where pos is on the disc, in bytes. Without knowing where the first
// layer ends, that is everywhere where it could be.
func (d Disc) Video(pos int64) Ring {
	const first = 24.
	layer, layers := 4.7e9, 1. // capacity, for one layer
	size, p := float64(d.DiscSize), float64(pos)
	switch {
	case d.Bluray && size > 2*33.4e9:
		layer, layers = 33.4e9, 3
	case d.Bluray && size > 2*25.03e9:
		layer, layers = 33.4e9, 2
	case d.Bluray && size > 25.03e9:
		layer, layers = 25.03e9, 2
	case d.Bluray:
		layer = 25.03e9
		if d.FirstLayer > 0 {
			layers = 2
		}
	case size > 4.71e9 || d.FirstLayer > 0:
		layer, layers = 4.27e9, 2
	}
	radius := func(used float64) float64 { // of the first layer
		n := min(layers-1, math.Floor(p/used))
		at := p - n*used
		if int(n)%2 == 1 && !d.Parallel { // the second layer is read from the outside in
			at = used - at
		}
		return math.Sqrt(first*first + min(1, max(0, at/layer))*(last*last-first*first))
	}
	var r []float64
	switch {
	case layers == 1:
		r = append(r, radius(layer))
	case d.FirstLayer > 0:
		r = append(r, radius(float64(d.FirstLayer)))
	default:
		// The second layer can't have more than the first, because it ends further in.
		least, most := size/layers, max(layer, size/layers)
		r = append(r, radius(least), radius(most))
		// In between, it is furthest out if a layer ends right there.
		for n := 1.; n < layers; n++ {
			if used := p / n; used > least && used < most {
				r = append(r, radius(used))
			}
		}
	}
	return Ring{slices.Min(r) - Tolerance, slices.Max(r) + Tolerance}
}

// CD returns where the sectors of a CD are whose program has the given length. It isn't
// known how fast the CD was recorded, so that is everywhere where they could be.
func CD(length, from, to int) Ring {
	const (
		first = 25.
		// 1.2 to 1.4 m/s are allowed, with 1.6 µm from track to track.
		slow = 1200 * 0.0016 / math.Pi / 75 // area of a sector
		fast = 1400 * 0.0016 / math.Pi / 75
	)
	// It must fit on the disc, so long CDs are written more densely.
	most := (last*last - first*first) / float64(max(1, length))
	radius := func(sector int, area float64) float64 {
		return math.Sqrt(first*first + float64(max(0, sector))*min(area, most))
	}
	return Ring{radius(from, slow) - Tolerance, radius(to, fast) + Tolerance}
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
