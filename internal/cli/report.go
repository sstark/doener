package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/sstark/doener/internal/engine"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/record"
	"github.com/sstark/doener/internal/triage"
	"github.com/sstark/doener/internal/version"
)

func (b *builder) addReport() {
	var output string
	var subtitles bool
	c := b.forJob("report", "Pack what is known about a job for a bug report", func(*job.Job) bool { return true },
		func(a *app, j *job.Job) error { return a.report(j, output, subtitles) })
	c.Long = c.Short + ".\n\nIt asks what went wrong and what would have been right. The file is only written, not sent."
	c.Flags().StringVarP(&output, "output", "o", "", "file to write (default doener-report-<job>.tar.gz)")
	c.Flags().BoolVar(&subtitles, "with-subtitles", false, "include the subtitles that the AI has read")
}

// recordLog has the log recorded as well.
func recordLog(e *engine.Engine) {
	if e.Records != nil {
		log.SetOutput(io.MultiWriter(log.Writer(), e.Records))
	}
}

// contents explains the files of a report.
var contents = map[string]string{
	"summary.txt": "what is wrong", "expected.json": "your answers", "job.json": "the job", "versions.txt": "versions of the programs",
	record.MakeMKV: "what MakeMKV said", record.Disc: "what was on the disc", record.CD: "how the tracks were read", record.Pulse: "how the rip went", record.Probe: "tracks of the files",
	strings.TrimSuffix(record.HTTP, ".gz"): "answers of the web services", record.Identify: "how it was identified",
	record.Evidence: "what the AI had to go by", record.Tools: "programs that failed", record.Log: "the log",
}

func (a *app) report(j *job.Job, output string, subtitles bool) error {
	dir := record.Dir(a.config.StateDir, j.ID)
	if !recorded(j, dir) {
		hint := ""
		if !a.config.Record {
			hint = "\nRecording is turned off: set record = true in the configuration first."
		}
		return errors.New("the rip of this disc was not recorded, so a report would not help to find the problem." + hint +
			"\nPlease rip the disc again (doener run --once --force) and make a report of the new job.")
	}
	name := "doener-report-" + j.ID
	if output == "" {
		output = name + ".tar.gz"
	}
	if _, err := os.Stat(output); err == nil { // before asking
		return fmt.Errorf("%s exists already; delete it or use --output", output)
	}
	expected, err := a.interview(j)
	if err != nil {
		return err
	}
	redact := strings.NewReplacer(a.config.Redactions()...)
	summary := redact.Replace(triage.Summary(j, expected, triage.Judge(j, dir, expected), version.String()))
	more := map[string]string{"summary.txt": summary, "versions.txt": a.versions()}
	for file, v := range map[string]any{"job.json": j, "expected.json": expected} {
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		more[file] = redact.Replace(string(b)) + "\n"
	}
	f, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s exists already; delete it or use --output", output)
	}
	if err != nil {
		return err
	}
	list, err := record.Pack(f, name, dir, more, subtitles)
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(output)
		return err
	}
	fmt.Fprintf(a.out, "\nReport about %s:\n", j.Name())
	left := 0
	for _, p := range list {
		what := contents[filepath.Base(p.Name)]
		if strings.HasSuffix(p.Name, ".toml") {
			what = "your settings, without keys"
		}
		fmt.Fprintf(a.out, "  %-28s %6.1f kB  %s\n", p.Name, float64(p.Size)/1000, what)
		left += p.Private
	}
	if left > 0 {
		fmt.Fprintln(a.out, "Subtitles were left out. If the AI got an episode wrong, --with-subtitles helps.")
	}
	fmt.Fprintf(a.out, "\n%s", summary)
	fmt.Fprintln(a.out, "The cause is only a guess. Please send the report in any case.")
	fmt.Fprintf(a.out, "\nWritten to %s. Nothing was sent. Keys, your e-mail address and the path of your\n"+
		"home directory are removed, but have a look before you attach it to a public issue:\nhttps://github.com/sstark/doener/issues/new/choose\n", output)
	return nil
}

// recorded reports whether the rip was recorded, and not only what came later.
func recorded(j *job.Job, dir string) bool {
	file := record.MakeMKV
	if j.Kind == job.Music {
		file = record.Disc
	}
	_, err := os.Stat(filepath.Join(dir, file))
	return err == nil
}

// versions lists what may make a difference. MakeMKV tells its own in its output.
func (a *app) versions() string {
	var out strings.Builder
	fmt.Fprintln(&out, "doener", version.String())
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		for line := range strings.Lines(string(b)) {
			if name, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
				fmt.Fprintln(&out, strings.Trim(strings.TrimSpace(name), `"`))
			}
		}
	}
	for _, c := range [][]string{{"uname", "-srm"}, {"ffmpeg", "-version"}, {a.config.Encode.Command, "--version"}, {a.config.CD.Command, "-V"},
		{"flac", "--version"}, {"fpcalc", "-version"}, {"tesseract", "--version"}} {
		var stderr bytes.Buffer
		cmd := exec.Command(c[0], c[1:]...)
		cmd.Stderr = &stderr
		b, err := cmd.Output()
		if len(b) == 0 { // cdparanoia
			b = stderr.Bytes()
		}
		line := "not found"
		if !errors.Is(err, exec.ErrNotFound) {
			line = ""
			for l := range strings.Lines(string(b)) {
				// HandBrake reports about the hardware first.
				if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "[") {
					line = l
					break
				}
			}
		}
		fmt.Fprintf(&out, "%s: %s\n", filepath.Base(c[0]), line)
	}
	return out.String()
}
