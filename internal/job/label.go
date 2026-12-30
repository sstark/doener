package job

import (
	"regexp"
	"strconv"
	"strings"
)

// Label is what can be read from a volume label like FRIENDS_S1_D2.
type Label struct {
	Title  string
	Season int // 0 = unknown
	Disc   int // 0 = unknown
}

var (
	seasonDisc = regexp.MustCompile(`(?i)\bS(\d{1,2})\s?D(\d{1,2})\b`)
	season     = regexp.MustCompile(`(?i)\b(?:SEASON|STAFFEL|SERIES|SAISON|TEMPORADA|S)\s?(\d{1,2})\b`)
	seasonPre  = regexp.MustCompile(`(?i)\b(\d{1,2})\s?(?:STAFFEL|(?:ST|ND|RD|TH) SEASON)\b`)
	disc       = regexp.MustCompile(`(?i)\b(?:DISC|DISK|DVD|CD|BD|D)\s?(\d{1,2})\b`)
	noise      = regexp.MustCompile(`(?i)\b(?:DVD|DVD9|DVD5|BD|BLU ?RAY|BLURAY|UHD|4K|PAL|NTSC|DISC|DISK|DVDVIDEO|R[1-6]|16X9|4X3|WS|FS|` +
		`WIDESCREEN|FULLSCREEN|COMPLETE|SPECIAL EDITION|COLLECTORS EDITION|DIRECTORS CUT|EXTENDED EDITION|REGION ?[1-6AB])\b`)
	generic = regexp.MustCompile(`(?i)^(?:DVD ?VIDEO|VIDEO ?TS|BDROM|BLURAY|LOGICAL VOLUME ID|UNTITLED|NEW|NEW VOLUME|VIDEO|MOVIE|CDROM|DISC|VOLUME|NO ?NAME|MY ?DISC|UNDEFINED|[\W\d]*)$`)
	spaces  = regexp.MustCompile(`\s+`)
)

// ParseLabel takes a volume label or disc name apart.
func ParseLabel(s string) Label {
	var l Label
	s = strings.NewReplacer("_", " ", ".", " ", "™", "", "®", "").Replace(s)
	// Every match ends the title: what follows a season or disc number is
	// hardly ever part of it.
	cut := len(s)
	grab := func(re *regexp.Regexp, into ...*int) {
		m := re.FindStringSubmatchIndex(s)
		if m == nil {
			return
		}
		for i, p := range into {
			if *p == 0 {
				*p, _ = strconv.Atoi(s[m[2+2*i]:m[3+2*i]])
			}
		}
		if m[0] > 0 {
			cut = min(cut, m[0])
		}
	}
	grab(seasonDisc, &l.Season, &l.Disc)
	grab(seasonPre, &l.Season)
	grab(season, &l.Season)
	grab(disc, &l.Disc)
	s = noise.ReplaceAllString(s[:cut], " ")
	s = strings.Trim(spaces.ReplaceAllString(s, " "), " -:,")
	if !generic.MatchString(s) {
		l.Title = s
	}
	return l
}
