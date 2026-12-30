package identify

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

var umlauts = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "æ", "ae", "ø", "o", "&", " and ")

// fold reduces a title to plain lower case words. Labels spell umlauts either
// as AE or as A, so there are two ways.
func fold(s string, expand bool) string {
	s = norm.NFC.String(strings.ToLower(s))
	if expand {
		s = umlauts.Replace(s)
	}
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		case unicode.Is(unicode.Mn, r), r == '\'', r == '’':
		default:
			b.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// Similarity compares two titles, 0 to 1, ignoring case, accents, spacing and
// leading articles.
func Similarity(a, b string) float64 {
	best := 0.0
	for _, expand := range []bool{true, false} {
		best = max(best, dice(squash(fold(a, expand)), squash(fold(b, expand))))
	}
	return best
}

func squash(s string) string {
	for _, art := range []string{"the ", "der ", "die ", "das ", "a "} {
		s = strings.TrimPrefix(s, art)
	}
	return strings.ReplaceAll(s, " ", "")
}

// dice is the bigram similarity.
func dice(a, b string) float64 {
	if a == b {
		if a == "" {
			return 0
		}
		return 1
	}
	ra, rb := []rune(a), []rune(b)
	if len(ra) < 2 || len(rb) < 2 {
		return 0
	}
	count := map[[2]rune]int{}
	for i := range len(ra) - 1 {
		count[[2]rune{ra[i], ra[i+1]}]++
	}
	hits := 0
	for i := range len(rb) - 1 {
		k := [2]rune{rb[i], rb[i+1]}
		if count[k] > 0 {
			count[k]--
			hits++
		}
	}
	return 2 * float64(hits) / float64(len(ra)+len(rb)-2)
}
