package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/sstark/doener/internal/httpx"
	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/triage"
)

var mbLink = regexp.MustCompile(`(?i)(release-group|release)?/?([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})`)

// line asks until there is an answer that check accepts.
func (a *app) line(prompt string, check func(string) error) error {
	for {
		fmt.Fprint(a.out, prompt)
		text, err := a.in.ReadString('\n')
		text = strings.TrimSpace(text)
		if err != nil && text == "" {
			fmt.Fprintln(a.out)
			return errors.New("no report without these answers")
		}
		if err := check(text); err != nil {
			fmt.Fprintln(a.out, err)
			continue
		}
		return nil
	}
}

// interview asks what went wrong, and what would have been right.
func (a *app) interview(j *job.Job) (x triage.Expected, err error) {
	id, err := identify.New(a.config, a.store)
	if err != nil {
		return x, err
	}
	fmt.Fprintf(a.out, "%s  %s  (label %s)\n", j.ID, j.Name(), j.Label)
	a.files(j)
	fmt.Fprintln(a.out, "\nWhat went wrong?")
	type kind struct{ problem, text string }
	kinds := []kind{{triage.Title, "it was taken for something else"}, {triage.Episodes, "right show, but wrong episodes or season"},
		{triage.Asked, "doener asked, but should have known"}, {triage.Rip, "ripping failed, or something is missing"},
		{triage.Encode, "encoding, tagging or filing failed"}, {triage.Other, "something else"}}
	if j.Kind == job.Music {
		kinds = append(kinds[:1], kinds[2:]...)
		if a.config.Library.Audiobooks != "" { // otherwise everything is music
			kinds = slices.Insert(kinds, 1, kind{triage.Kind, "right album, but audiobook and music were mixed up"})
		}
	}
	for i, k := range kinds {
		fmt.Fprintf(a.out, "  %d. %s\n", i+1, k.text)
	}
	if err := a.line("number: ", func(s string) error {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > len(kinds) {
			return fmt.Errorf("please enter a number from 1 to %d", len(kinds))
		}
		x.Problem = kinds[n-1].problem
		return nil
	}); err != nil {
		return x, err
	}
	switch x.Problem {
	case triage.Title, triage.Asked:
		err = a.askWork(j, id, &x)
	case triage.Kind:
		err = a.line("What is it really, audiobook or music? ", func(s string) error {
			switch strings.ToLower(s) {
			case "audiobook":
				x.Audiobook = true
			case "music":
			default:
				return errors.New(`please enter "audiobook" or "music"`)
			}
			return nil
		})
	case triage.Episodes:
		if i := j.Identity; i != nil && i.Type == "tv" && i.TMDBID != 0 {
			x.Type, x.TMDBID, x.Name, x.Season = "tv", i.TMDBID, i.Title, i.Season
		} else if err = a.askWork(j, id, &x); err != nil {
			return x, err
		}
		err = a.askEpisodes(j, &x)
	default:
		err = a.line("What happened, and what did you expect? ", func(s string) error {
			if s == "" {
				return errors.New("please describe it in a few words")
			}
			x.Text = s
			return nil
		})
	}
	return x, err
}

// askWork asks for the entry in the database, and looks whether it is there.
func (a *app) askWork(j *job.Job, id *identify.Identifier, x *triage.Expected) error {
	db, example := "TMDB", "https://www.themoviedb.org/movie/841"
	if j.Kind == job.Music {
		db, example = "MusicBrainz", "https://musicbrainz.org/release/..."
	}
	fmt.Fprintf(a.out, "\nWhat is it really? Please look for it in %s and enter the link, e.g.\n%s\n", db, example)
	fmt.Fprintln(a.out, "  none = it isn't there   ? = I don't know")
	// The user has corrected it already.
	filed := j.Identity != nil && (j.Decision.TMDBID != 0 || j.Decision.ReleaseID != "")
	if filed {
		fmt.Fprintf(a.out, "  empty = as it is now: %s\n", j.Name())
	}
	return a.line("link: ", func(s string) error {
		switch {
		case s == "?":
			x.Unknown = true
			return nil
		case strings.EqualFold(s, "none"):
			x.NoEntry = true
			return nil
		case s == "" && filed:
			x.Type, x.TMDBID, x.Name = j.Identity.Type, j.Identity.TMDBID, j.Name()
			if al := j.Identity.Album; al != nil {
				x.Release, x.Group = al.ReleaseID, al.GroupID
			}
			return nil
		}
		found := *x
		if j.Kind == job.Music {
			m := mbLink.FindStringSubmatch(s)
			if m == nil {
				return errors.New("that is not a link to a release in MusicBrainz")
			}
			found.Type = "music"
			uuid := strings.ToLower(m[2])
			if strings.EqualFold(m[1], "release-group") {
				found.Group = uuid
				*x = found
				return nil
			}
			found.Release = uuid
			r, err := id.MB.Release(context.Background(), uuid)
			switch {
			case errors.Is(err, httpx.ErrNotFound):
				return errors.New("MusicBrainz has no such release")
			case err != nil:
				fmt.Fprintf(a.out, "(can't look it up: %v)\n", err)
			default:
				found.Group, found.Name = r.Group.ID, r.Title
			}
		} else {
			d, err := identify.Parse(&job.Job{Kind: j.Kind}, s)
			if err != nil || d.TMDBID == 0 {
				return errors.New("that is not a link to a movie or show in TMDB")
			}
			if x.Problem == triage.Episodes && d.Type != "tv" {
				return errors.New("that is a movie, not a show")
			}
			found.Type, found.TMDBID = d.Type, d.TMDBID
			w, err := id.TMDB.Get(context.Background(), d.Type == "tv", d.TMDBID)
			switch {
			case errors.Is(err, httpx.ErrNotFound):
				return errors.New("TMDB has no such entry")
			case err != nil:
				fmt.Fprintf(a.out, "(can't look it up: %v)\n", err)
			default:
				found.Name = w.Title
				if w.Year != 0 {
					found.Name += fmt.Sprintf(" (%d)", w.Year)
				}
			}
		}
		if found.Name != "" {
			fmt.Fprintln(a.out, "That is", found.Name+".")
		}
		*x = found
		return nil
	})
}

// askEpisodes asks for the season and the episodes of the titles.
func (a *app) askEpisodes(j *job.Job, x *triage.Expected) error {
	if x.NoEntry || x.Unknown {
		return nil
	}
	prompt := "\nWhich season is it? "
	if x.Season != 0 {
		prompt = fmt.Sprintf("\nWhich season is it? (empty = %d) ", x.Season)
	}
	if err := a.line(prompt, func(s string) error {
		n, err := strconv.Atoi(cmp.Or(s, strconv.Itoa(x.Season)))
		if err != nil || n < 0 || s == "" && n == 0 {
			return errors.New("please enter the number of the season")
		}
		x.Season = n
		return nil
	}); err != nil {
		return err
	}
	// The same form as in "doener answer", which needs a proposal to know what is
	// an episode.
	with := *j
	if j.Question == nil || j.Question.Kind != job.AskEpisodes {
		now := map[int][]int{}
		if j.Identity != nil {
			for t, item := range j.Identity.Items {
				if item.Role == job.RoleEpisode {
					now[t] = item.Episodes
				}
			}
		}
		with.Question = &job.Question{Kind: job.AskEpisodes, Choices: []job.Choice{{Decision: job.Decision{Episodes: now}}}}
	}
	fmt.Fprintln(a.out, "Which episodes are the titles really? For example:")
	fmt.Fprintln(a.out, "  5-8                in this order\n  0=5, 1=6, 2=extra  title 0 is episode 5, and so on\n  ?                  I don't know")
	corrected := j.Decision.Episodes != nil
	if corrected {
		fmt.Fprintln(a.out, "  empty              as it is now")
	}
	return a.line("episodes: ", func(s string) error {
		switch {
		case s == "?":
			x.Unknown = true
			return nil
		case s == "" && corrected:
			x.Episodes = j.Decision.Episodes
			return nil
		}
		// "ok" and plain numbers would select a choice.
		if n, err := strconv.Atoi(s); err == nil {
			s = fmt.Sprintf("%d-%d", n, n)
		}
		d, err := identify.Parse(&with, s)
		if err != nil {
			return err
		}
		if len(d.Episodes) == 0 {
			return errors.New("please enter the episodes")
		}
		x.Episodes = d.Episodes
		return nil
	})
}
