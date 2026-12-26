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

func TestSpace(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	install := func(script string) {
		if err := os.WriteFile(dir+"/notify-send", []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c := &config.Config{StagingDir: dir, NotifyCommand: []string{"sh", "-c", `echo "$1" >>` + dir + "/events", "sh"}}
	e := &Engine{Config: c, alerts: make(chan string, 10)}
	low := e.checkSpace(false)
	if low || len(e.alerts) != 0 {
		t.Error("warned without a limit")
	}
	c.MinFreeGB = 1 << 30
	for range 3 {
		low = e.checkSpace(low)
	}
	if b, _ := os.ReadFile(dir + "/events"); !low || len(e.alerts) != 1 || string(b) != "error\n" {
		t.Errorf("%v %d %q", low, len(e.alerts), b)
	}
	next := ""
	install("exit 1") // the desktop isn't there yet
	if err := e.popupAlerts(t.Context(), &next); err == nil || next == "" {
		t.Error("lost", err)
	}
	install(`echo "$@" >>` + dir + "/out")
	if err := e.popupAlerts(t.Context(), &next); err != nil || next != "" {
		t.Error(err, next)
	}
	b, _ := os.ReadFile(dir + "/out")
	if s := string(b); strings.Count(s, "\n") != 1 || !strings.Contains(s, "--urgency=critical") || !strings.Contains(s, "running out in "+dir) {
		t.Errorf("%q", s)
	}
	c.MinFreeGB = 0
	if e.checkSpace(low) {
		t.Error("still low")
	}
}

func TestIsService(t *testing.T) {
	t.Setenv("SYSTEMD_EXEC_PID", "1") // inherited
	if isService() {
		t.Error("not a service")
	}
}
