package identify

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/job"
)

// Help explains the possible answers to a kind of question.
func Help(kind string) string {
	const park = "  park                      leave the files alone for now\n"
	const search = "  search <words>            look for something else\n"
	const book = "  audiobook                 file it as an audiobook\n  music                     file it as music, not as an audiobook\n"
	switch kind {
	case job.AskExists:
		return park
	case job.AskLanguages:
		return `  all                       keep all languages
  keep de, en               keep the audio in these languages
` + park
	case job.AskVersions:
		return `  all                       keep all versions
  keep 1, 3                 keep several versions, here numbers 1 and 3
  keep 1, 2=Uncut           keep 1 and 2, with "Uncut" in the file name of number 2
` + search + "  movie <title> (<year>)    it's another movie\n" + park
	case job.AskPart:
		return "  part <n>                  part of the movie\n" + search + "  movie <title> (<year>)    it's another movie\n" + park
	case job.AskDisc:
		return "  disc <n>                  number of the disc\n  search <artist album>     it's another album\n" +
			"  album <artist> / <title> (<year>)   enter it by hand\n" + book + park
	case job.AskSeason:
		return "  season <n>                season number (0 = specials)\n" + search + park
	case job.AskEpisodes:
		return `  5-8                       the episodes in disc order
  0=5, 1=6+7, 2=extra, 3=skip   title number = episode(s)
` + "  season <n>                it's another season\n" + search + park
	case job.AskRelease:
		return "  search <artist album>     search MusicBrainz\n" +
			"  mb <release-id or URL>    a certain MusicBrainz release\n" +
			"  album <artist> / <title> (<year>)   enter it by hand; add disc 1/2 to the title if there are several\n" + book + park
	}
	return search + `  movie <title> (<year>)    enter it by hand
  tv <title> (<year>)       enter it by hand
  tmdb movie|tv <id>        a certain TMDB entry (or paste its URL)
` + park
}

// QuestionKind is what the job wants to know, also if nothing is open.
func QuestionKind(j *job.Job) string {
	switch {
	case j.Question != nil:
		return j.Question.Kind
	case j.Kind == job.Music:
		return job.AskRelease
	}
	return job.AskWork
}

var (
	withYear = regexp.MustCompile(`^(.*?)\s*\((\d{4})\)$`)
	tmdbURL  = regexp.MustCompile(`themoviedb\.org/(movie|tv)/(\d+)`)
	uuid     = regexp.MustCompile(`[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}`)
	epRange  = regexp.MustCompile(`^(\d+)(?:\s*-\s*(\d+))?$`)
)

// Parse turns an answer into a decision.
func Parse(j *job.Job, text string) (job.Decision, error) {
	var none job.Decision
	text = strings.TrimSpace(text)
	kind := QuestionKind(j)

	// "ok" and plain numbers select a choice.
	if n, err := strconv.Atoi(text); err == nil || strings.EqualFold(text, "ok") {
		if err != nil {
			n = 1
		}
		if j.Question == nil || n < 1 || n > len(j.Question.Choices) {
			return none, fmt.Errorf("there is no choice %d", n)
		}
		return j.Question.Choices[n-1].Decision, nil
	}
	if m := tmdbURL.FindStringSubmatch(text); m != nil && j.Kind == job.Video {
		id, err := strconv.Atoi(m[2])
		return job.Decision{Type: m[1], TMDBID: id}, err
	}

	word, rest, _ := strings.Cut(text, " ")
	rest = strings.TrimSpace(rest)
	title, year := rest, 0
	suffix := ""
	if name, _, _ := splitDisc(rest); j.Kind == job.Music && withYear.MatchString(name) {
		title, suffix = name, rest[len(name):] // "The Wall (1979) disc 2"
	}
	if m := withYear.FindStringSubmatch(title); m != nil {
		title = m[1] + suffix
		year, _ = strconv.Atoi(m[2])
	}
	switch word = strings.ToLower(word); {
	case word == "park" && rest == "":
		return job.Decision{Park: true}, nil
	case word == "search" && rest != "":
		return job.Decision{Query: rest}, nil
	case j.Kind == job.Music && (word == "audiobook" || word == "music") && rest == "":
		book := word == "audiobook"
		return job.Decision{Audiobook: &book}, nil
	case j.Kind == job.Music && word == "mb":
		if id := uuid.FindString(strings.ToLower(rest)); id != "" {
			return job.Decision{Type: "music", ReleaseID: id}, nil
		}
		return none, errors.New("that is not a MusicBrainz ID")
	case j.Kind == job.Music && word == "album":
		artist, album, ok := strings.Cut(title, " / ")
		if !ok || artist == "" || album == "" {
			return none, errors.New("write it as: album <artist> / <title> (<year>)")
		}
		return job.Decision{Type: "music", Artist: strings.TrimSpace(artist), Title: strings.TrimSpace(album), Year: year}, nil
	case j.Kind == job.Video && (word == "movie" || word == "tv") && title != "":
		return job.Decision{Type: word, Title: title, Year: year}, nil
	case j.Kind == job.Video && word == "tmdb":
		t, id, _ := strings.Cut(rest, " ")
		n, err := strconv.Atoi(strings.TrimSpace(id))
		if err != nil || n < 1 || t != "movie" && t != "tv" {
			return none, errors.New("write it as: tmdb movie|tv <id>")
		}
		return job.Decision{Type: t, TMDBID: n}, nil
	case kind == job.AskPart && word == "part", kind == job.AskDisc && word == "disc":
		n, err := strconv.Atoi(rest)
		if err != nil || n < 1 || n > 99 {
			return none, fmt.Errorf("write it as: %s <n>", word)
		}
		if word == "part" {
			return job.Decision{Part: &n}, nil
		}
		for _, c := range j.Question.Choices {
			if c.Decision.Disc == n {
				return c.Decision, nil
			}
		}
		d := j.Question.Choices[0].Decision
		if d.ReleaseID != "" {
			return none, fmt.Errorf("the album has no disc %d", n)
		}
		d.Disc = n
		return d, nil
	case kind == job.AskLanguages && word == "keep":
		l, err := parseLanguages(j, rest)
		return job.Decision{Languages: l}, err
	case (kind == job.AskVersions || kind == job.AskLanguages) && word == "all" && rest == "":
		return j.Question.Choices[len(j.Question.Choices)-1].Decision, nil
	case kind == job.AskVersions && word == "keep" && rest != "":
		v, err := parseVersions(j, rest)
		return job.Decision{Versions: v}, err
	case word == "season" && (kind == job.AskSeason || kind == job.AskEpisodes):
		n, err := strconv.Atoi(rest)
		if err != nil || n < 0 {
			return none, errors.New("write it as: season <n>")
		}
		return job.Decision{Season: &n}, nil
	case kind == job.AskEpisodes:
		m, err := parseEpisodes(j, text)
		return job.Decision{Episodes: m}, err
	}
	return none, fmt.Errorf("I don't understand %q", text)
}

func parseEpisodes(j *job.Job, text string) (map[int][]int, error) {
	// Start from the proposal, so that extras stay extras.
	proposal := map[int][]int{}
	if j.Question != nil && len(j.Question.Choices) > 0 {
		proposal = j.Question.Choices[0].Decision.Episodes
	}
	out := map[int][]int{}
	var titles []int // that are episodes
	for _, f := range slices.Concat(j.Files, j.Lost()) {
		out[f.Title] = slices.Clone(proposal[f.Title])
		if p := proposal[f.Title]; len(p) > 0 && p[0] != job.LeaveOut {
			titles = append(titles, f.Title)
		}
	}
	slices.Sort(titles)

	if m := epRange.FindStringSubmatch(text); m != nil {
		from, _ := strconv.Atoi(m[1])
		to, _ := strconv.Atoi(m[2])
		if to-from+1 != len(titles) {
			return nil, fmt.Errorf("%d-%d are %d episodes, but there are %d titles; use the form 0=5, 1=6 instead", from, to, to-from+1, len(titles))
		}
		for i, t := range titles {
			out[t] = []int{from + i}
		}
		return out, nil
	}

	for part := range strings.SplitSeq(text, ",") {
		left, right, ok := strings.Cut(part, "=")
		t, err := strconv.Atoi(strings.TrimSpace(left))
		if !ok || err != nil {
			return nil, fmt.Errorf("I don't understand %q", strings.TrimSpace(part))
		}
		if _, exists := out[t]; !exists {
			return nil, fmt.Errorf("there is no title %d", t)
		}
		switch right = strings.ToLower(strings.TrimSpace(right)); right {
		case "extra":
			out[t] = []int{}
		case "skip":
			out[t] = []int{job.LeaveOut}
		default:
			out[t] = nil
			for e := range strings.SplitSeq(right, "+") {
				n, err := strconv.Atoi(strings.TrimSpace(e))
				if err != nil || n < 0 {
					return nil, fmt.Errorf("%q is not an episode", e)
				}
				out[t] = append(out[t], n)
			}
		}
	}
	used := map[int]int{}
	for t, nums := range out {
		for _, n := range nums {
			if other, dup := used[n]; dup && n != job.LeaveOut {
				return nil, fmt.Errorf("titles %d and %d are both episode %d", min(t, other), max(t, other), n)
			}
			used[n] = t
		}
	}
	return out, nil
}

// Answer stores the user's answer. The job then goes back to the queue, or it
// has another question that follows from the answer. An earlier answer about
// versions or languages can be replaced until the encoding starts.
func Answer(s *job.Store, c config.Languages, id, text string) (*job.Job, error) {
	return s.Update(id, func(j *job.Job) error {
		switch j.State {
		case job.NeedsInput, job.Parked:
		default:
			if err := Reopen(j, c); err != nil {
				return err
			}
		}
		d, err := Parse(j, text)
		if err != nil {
			return err
		}
		j.Decision.Merge(d)
		j.Error, j.Attempts, j.RetryAt = "", 0, time.Time{}
		j.Logf("answer: %s", text)
		if d.Park { // the question stays, to be answered another time
			j.State = job.Parked
			j.Decision.Park = false
			return nil
		}
		j.Question = nil
		switch {
		case d.Add && j.Identity != nil:
			j.State = job.Prepared // this only comes up when publishing
		case (d.Part != nil || d.Versions != nil || d.Languages != nil) && j.Identity != nil:
			j.State = job.Ready
			if q := followUp(j, j.Identity, c); q != nil {
				j.State, j.Question = job.NeedsInput, q
			}
		default:
			j.State, j.Identity = job.Ripped, nil
			for i := range j.Files {
				if f := &j.Files[i]; j.Kind == job.Music && f.Dest == "" {
					f.Encoded = false // new tags
				}
			}
		}
		return nil
	})
}
