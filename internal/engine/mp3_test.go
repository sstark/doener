package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sstark/doener/internal/iso9660"
	"github.com/sstark/doener/internal/iso9660/isotest"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/media"
)

// song makes an MP3 file with tags like "album=Mine".
func (f *fixture) song(path string, seconds float64, tags ...string) isotest.File {
	f.Helper()
	tmp := filepath.Join(f.TempDir(), "a.mp3")
	args := []string{"-v", "error", "-f", "lavfi", "-i", "sine", "-t", fmt.Sprint(seconds)}
	for _, t := range tags {
		args = append(args, "-metadata", t)
	}
	if out, err := exec.Command("ffmpeg", append(args, tmp)...).CombinedOutput(); err != nil {
		f.Fatalf("%v: %s", err, out)
	}
	b, err := os.ReadFile(tmp)
	if err != nil {
		f.Fatal(err)
	}
	return isotest.File{Path: path, Data: b}
}

// insert rips a data disc and returns all jobs.
func (f *fixture) insert(label string, files ...isotest.File) []*job.Job {
	f.Helper()
	dev := f.dir + "/sr0"
	if err := os.WriteFile(dev, isotest.Image(label, true, files...), 0o644); err != nil {
		f.Fatal(err)
	}
	if err := f.e.ripData(context.Background(), dev); err != nil {
		f.Fatal(err)
	}
	jobs, err := f.e.Store.List()
	if err != nil {
		f.Fatal(err)
	}
	return jobs
}

func (f *fixture) tags(path string) map[string]string {
	f.Helper()
	info, err := media.Probe(f.Context(), filepath.Join(f.dir, path))
	if err != nil {
		f.Fatal(err)
	}
	return info.Tags
}

// An audiobook with proper tags needs no answer.
func TestMP3Book(t *testing.T) {
	f := setup(t)
	f.books()
	book := []string{"album=Mine", "artist=Jane Doe", "genre=Hörbuch", "composer=John Roe", "date=2001-05-01"}
	files := []isotest.File{
		f.song("/CD 10/01.mp3", 1, append(book, "title=Three", "track=1")...),
		f.song("/CD 2/01.mp3", 1, append(book, "title=One", "track=1")...),
		f.song("/CD 2/02 - Two.mp3", 1, book...),
		{Path: "/cover.jpg", Data: []byte("x")},
	}
	if jobs := f.insert("BOOK", files...); len(jobs) != 1 || len(jobs[0].Warnings) != 0 {
		t.Fatal(jobs)
	}
	f.want(f.work(), job.Done)
	f.exists("books/Jane Doe/Mine/01 - One.mp3", "books/Jane Doe/Mine/02 - Two.mp3", "books/Jane Doe/Mine/03 - Three.mp3")
	got := f.tags("books/Jane Doe/Mine/03 - Three.mp3")
	for k, want := range map[string]string{"title": "Three", "track": "3/3", "composer": "John Roe", "genre": "Audiobook", "date": "2001"} {
		if got[k] != want {
			t.Errorf("%s: %q", k, got[k])
		}
	}
	if jobs := f.insert("BOOK", files...); len(jobs) != 1 {
		t.Error("archived twice")
	}
}

// Without tags, doener asks, and takes the names of the files.
func TestMP3Untagged(t *testing.T) {
	f := setup(t)
	f.books()
	jobs := f.insert("MY_BOOK", f.song("/Jane Doe - Mine/a/01 One.mp3", 1), f.song("/Jane Doe - Mine/b/02_Two.mp3", 1))
	j := f.work()
	f.want(j, job.NeedsInput)
	if len(jobs) != 1 || len(j.Question.Choices) == 0 || !strings.HasPrefix(j.Question.Choices[0].Label, "Jane Doe - Mine (") {
		t.Fatalf("%+v", j.Question)
	}
	if c := j.Question.Choices; !strings.HasSuffix(c[0].Label, "as music") || !strings.HasSuffix(c[1].Label, "as an audiobook") {
		t.Errorf("%+v", c)
	}
	f.answer(j.ID, "2")
	f.want(f.work(), job.Done)
	f.exists("books/Jane Doe/Mine/01 - One.mp3", "books/Jane Doe/Mine/02 - Two.mp3")
	if _, err := Undo(f.e.Store, f.e.Config.Library, j.ID); err != nil {
		t.Fatal(err)
	}
	f.answer(j.ID, "album Me / Yours (1999)")
	f.want(f.work(), job.NeedsInput)
	f.answer(j.ID, "music")
	f.want(f.work(), job.Done)
	f.exists("music/Me/Yours/02 - Two.mp3")
	if got := f.tags("music/Me/Yours/02 - Two.mp3"); got["artist"] != "Me" || got["album"] != "Yours" {
		t.Error(got)
	}
}

// If the tags name the album, but not what it is, doener only asks for that.
func TestMP3Unclear(t *testing.T) {
	for genre, c := range map[string]struct{ answer, path string }{
		"Speech":    {"2", "books/Jane Doe/Mine/01 - One.mp3"},
		"Other":     {"1", "music/Jane Doe/Mine/01 - One.mp3"},
		"":          {"audiobook", "books/Jane Doe/Mine/01 - One.mp3"},
		"Hard Rock": {"", "music/Jane Doe/Mine/01 - One.mp3"},
		"Audiobook": {"", "books/Jane Doe/Mine/01 - One.mp3"},
	} {
		t.Run(genre, func(t *testing.T) {
			f := setup(t)
			f.books()
			f.insert("X", f.song("/a.mp3", 1, "album=Mine", "artist=Jane Doe", "title=One", "genre="+genre))
			j := f.work()
			if c.answer != "" {
				f.want(j, job.NeedsInput)
				if j.Question.Text != "Is Jane Doe - Mine music or an audiobook?" {
					t.Error(j.Question.Text)
				}
				f.answer(j.ID, c.answer)
				j = f.work()
			}
			f.want(j, job.Done)
			f.exists(c.path)
		})
	}
}

// The discs of a set are told apart by their labels. Otherwise, doener asks.
func TestMP3Set(t *testing.T) {
	book := []string{"album=Mine", "artist=Jane Doe gelesen von John Roe", "title=Mine"}
	type disc struct {
		label, file string
	}
	for name, c := range map[string]struct {
		discs []disc
		want  []string // number of each disc, "" = asks
	}{
		"label":     {[]disc{{"MINE_CD3", "01"}, {"MINE_CD1", "01"}, {"MINE_CD2", "01"}}, []string{"3", "1", "2"}},
		"numbers":   {[]disc{{"A", "001"}, {"A", "002"}}, []string{"1", ""}}, // the order doesn't matter
		"later":     {[]disc{{"MINE_CD3", "01"}, {"MINE", "01"}}, []string{"3", ""}},
		"unrelated": {[]disc{{"MP3_CD4", "01"}, {"MP3_CD5", "01"}}, []string{"1", ""}},
		"twice":     {[]disc{{"MINE_CD1", "01"}, {"MINE_CD1", "01"}}, []string{"1", ""}},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.books()
			for i, d := range c.discs {
				f.insert(d.label, f.song("/"+d.file+"_Mine.mp3", float64(i+1), book...))
				j := f.work()
				if c.want[i] == "" {
					f.want(j, job.NeedsInput)
					if j.Question.Kind != job.AskDisc {
						t.Errorf("%+v", j.Question)
					}
					continue
				}
				f.want(j, job.Done)
				if got := fmt.Sprint(j.Identity.Album.Disc); got != c.want[i] {
					t.Errorf("disc %d: %s", i, got)
				}
			}
		})
	}
}

// Several albums become a job each. One of them is known to MusicBrainz.
func TestMP3Albums(t *testing.T) {
	f := setup(t)
	files := []isotest.File{f.song("/Duo/b.mp3", 4.667, "album=Double", "artist=Duo", "track=1"), f.song("/Duo/a.mp3", 6.667, "album=Double", "artist=Duo", "track=2")}
	for i := range 3 {
		files = append(files, f.song(fmt.Sprintf("/Me/%d.mp3", i), 1, "album=Mine", "artist=Me", "genre=Jazz", fmt.Sprintf("title=Song %d", i), fmt.Sprintf("track=%d", 5+i)))
		files = append(files, f.song(fmt.Sprintf("/Mix/%d.mp3", i), 1, fmt.Sprintf("album=Hits %d", i), fmt.Sprintf("artist=A%d", i), fmt.Sprintf("title=Hit %d", i)))
	}
	if jobs := f.insert("ALL", files...); len(jobs) != 3 {
		t.Fatal(jobs)
	}
	f.work()
	f.exists("music/Duo/Double/1-01 - Song 1.1.mp3", "music/Duo/Double/1-02 - Song 1.2.mp3", "music/Me/Mine/05 - Song 0.mp3", "music/Me/Mine/07 - Song 2.mp3")
	if got := f.tags("music/Me/Mine/05 - Song 0.mp3"); got["genre"] != "Jazz" {
		t.Error(got)
	}
	jobs, _ := f.e.Store.List()
	open := 0
	for _, j := range jobs {
		if j.Fingerprint == "" {
			t.Error("no fingerprint", j.Name())
		}
		if j.State == job.NeedsInput {
			open++
			if c := j.Question.Choices; len(c) == 0 || !strings.HasPrefix(c[0].Label, "Various Artists - Mix") {
				t.Errorf("%+v", c)
			}
		}
	}
	if open != 1 {
		t.Error(open, "questions")
	}
}

// mkisofs made this image with Rock Ridge, where one name is too long for its place.
func TestRockRidge(t *testing.T) {
	dev := t.TempDir() + "/sr0"
	if err := os.WriteFile(dev, isotest.RockRidge(t), 0o644); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range findMP3(t.Context(), dev).files {
		got = append(got, f.Path)
	}
	long := strings.Repeat("sehr ", 45)
	if want := []string{"/Kapitel 1/2 - Größe.mp3", "/Kapitel 1/10 - " + long + "lang.mp3", "/Kapitel 2/1 - Ende.mp3"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// Other discs are left to MakeMKV.
func TestNoMP3(t *testing.T) {
	for name, files := range map[string][]isotest.File{
		"video": {{Path: "/BONUS/01.MP3", Data: []byte("x")}, {Path: "/VIDEO_TS/VIDEO_TS.IFO"}},
		"other": {{Path: "/README.TXT"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.disc("DUNE", 40)
			if jobs := f.insert("X", files...); len(jobs) != 1 || jobs[0].Kind != job.Video {
				t.Error(jobs)
			}
		})
	}
}

// broken can't read some blocks.
type broken struct{ bad []int64 }

func (r broken) ReadAt(b []byte, at int64) (int, error) {
	for i := range b {
		if slices.Contains(r.bad, (at+int64(i))/iso9660.Block) {
			return i, errors.New("input/output error")
		}
		b[i] = 1
	}
	return len(b), nil
}

func TestMP3ReadErrors(t *testing.T) {
	dst := t.TempDir() + "/a"
	f := iso9660.File{Start: 10 * iso9660.Block, Size: 100*iso9660.Block + 5}
	bad, err := copyFile(t.Context(), broken{[]int64{12, 110}}, f, dst, func(int64) {})
	if err != nil || !slices.Equal(bad, []int64{12 * iso9660.Block, 110 * iso9660.Block}) {
		t.Fatal(bad, err)
	}
	b, _ := os.ReadFile(dst)
	if int64(len(b)) != f.Size || b[2*iso9660.Block-1] != 1 || b[2*iso9660.Block] != 0 || b[3*iso9660.Block] != 1 || b[len(b)-1] != 0 {
		t.Error("wrong content")
	}
	var all []int64
	for i := range int64(200) {
		all = append(all, i)
	}
	if _, err := copyFile(t.Context(), broken{all}, f, dst, func(int64) {}); !errors.Is(err, errUnreadable) {
		t.Error(err)
	}
}
