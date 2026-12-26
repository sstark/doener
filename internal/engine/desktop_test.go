package engine

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/job"
)

func TestPopup(t *testing.T) {
	dir := t.TempDir()
	install := func(script string) {
		if err := os.WriteFile(dir+"/notify-send", []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	s, err := job.Open(dir + "/state")
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{Config: &config.Config{}, Store: s}
	now := time.Now()
	add := func(title string, asked time.Time) string {
		j := &job.Job{State: job.NeedsInput, Label: title, Question: &job.Question{Text: "Which <one>?\nMore", Asked: asked}}
		if err := s.Create(j, dir); err != nil {
			t.Fatal(err)
		}
		return j.ID
	}
	shown := map[string]bool{}
	popup := func() string {
		t.Helper()
		os.Remove(dir + "/out")
		if err := e.popup(context.Background(), shown, now); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(dir + "/out")
		return string(b)
	}
	one := add("Tom & Jerry", now.Add(-time.Minute))
	add("too fresh", now)

	install("exit 1") // the desktop isn't there yet
	if err := e.popup(context.Background(), shown, now); err == nil || len(shown) != 0 {
		t.Error(err, shown)
	}
	install(`shift 3; printf '%s|' "$@" >` + dir + "/out")
	if got, want := popup(), "Tom & Jerry|Which &lt;one&gt;?\n\ndoener answer "+one+"|"; got != want {
		t.Errorf("%q", got)
	}
	if got := popup(); got != "" {
		t.Errorf("again: %q", got)
	}
	add("A", now.Add(-time.Hour))
	now = now.Add(time.Minute)
	if got := popup(); !strings.HasPrefix(got, "2 open questions|") || !strings.Contains(got, "• too fresh\n") {
		t.Errorf("%q", got)
	}
}

func TestIsService(t *testing.T) {
	t.Setenv("SYSTEMD_EXEC_PID", "1") // inherited
	if isService() {
		t.Error("not a service")
	}
}
