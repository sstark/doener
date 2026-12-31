package engine

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/sstark/doener/internal/drive"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/record"
)

func TestRipCD(t *testing.T) {
	f := setup(t)
	f.e.Config.CD.Command = f.dir + "/cdparanoia"
	// Called as: -q -d device [-Z] track file. Track 2 needs -Z, 3 is unreadable.
	if err := writeScript(f.e.Config.CD.Command, `#!/bin/sh
for a; do track=$out; out=$a; done
case "$track $*" in
3*|"2 -q -d /dev/null 2"*) echo scratched >&2; exit 1;;
esac
exec ffmpeg -v error -y -f lavfi -i sine -t 1 -ar 44100 -ac 2 "$out"
`); err != nil {
		t.Fatal(err)
	}
	text := make([]byte, 18)
	text[0] = 0x80
	copy(text[4:16], "Mine\x00One\x00Two\x00")
	raw := RawCD{Entries: []drive.Track{{Number: 1, LBA: 300}, {Number: 2, LBA: 10000}, {Number: 3, LBA: 20000}}, Leadout: 30000, Text: text}
	if err := f.e.ripRawCD(t.Context(), "/dev/null", raw, nil); err != nil {
		t.Fatal(err)
	}
	jobs, _ := f.e.Store.List()
	j := jobs[0]
	f.want(j, job.Ripped)
	var titles []int
	for _, x := range j.Files {
		titles = append(titles, x.Title)
	}
	if !reflect.DeepEqual(titles, []int{0, 1, 2}) || j.CDText.Title != "Mine" || j.DiscName != "Mine" {
		t.Errorf("%+v", j)
	}
	if w := strings.Join(j.Warnings, "\n"); len(j.Warnings) != 3 || !strings.Contains(w, "track 2 was read without error correction") ||
		!strings.Contains(w, "track 3: ") || !strings.Contains(w, readErrors) {
		t.Error(w)
	}
	dir := record.Dir(f.e.Config.StateDir, j.ID)
	runs := record.Read[struct {
		Track  *int
		Error  string
		Output string
	}](dir, record.CD)
	failed := 0
	for _, r := range runs {
		if r.Track != nil && strings.Contains(r.Output, "scratched") && r.Error != "" {
			failed++
		}
	}
	if failed != 3 { // once for track 2, twice for 3
		t.Error(failed, runs)
	}

	// Nothing can be read at all.
	if err := writeScript(f.e.Config.CD.Command, "#!/bin/sh\nexit 1\n"); err != nil {
		t.Fatal(err)
	}
	raw.Leadout++ // another disc
	if err := f.e.ripRawCD(t.Context(), "/dev/null", raw, nil); err == nil {
		t.Error("no error")
	}
	jobs, _ = f.e.Store.List()
	f.want(jobs[1], job.Failed)
	if e := jobs[1].Error; !strings.HasPrefix(e, "nothing could be ripped: track 1") || strings.Contains(e, readErrors) || exists(jobs[1].Dir) {
		t.Error(e)
	}
}

// A CD that can't be read leaves a trace, so that it can be reported.
func TestUnreadableCD(t *testing.T) {
	f := setup(t)
	if err := f.e.ripRawCD(t.Context(), "/dev/null", RawCD{}, errors.New("read TOC: input/output error")); err == nil {
		t.Error("no error")
	}
	if err := f.e.ripRawCD(t.Context(), "/dev/null", RawCD{Entries: []drive.Track{{Number: 1, Data: true}}, Leadout: 100}, nil); err == nil {
		t.Error("no error")
	}
	jobs, _ := f.e.Store.List()
	if len(jobs) != 2 {
		t.Fatal(jobs)
	}
	for _, j := range jobs {
		f.want(j, job.Failed)
		if b, err := os.ReadFile(record.Dir(f.e.Config.StateDir, j.ID) + "/" + record.Disc); err != nil || !strings.Contains(string(b), `"error"`) || exists(j.Dir) {
			t.Error(string(b), err)
		}
	}
}
