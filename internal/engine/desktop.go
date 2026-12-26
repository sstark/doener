package engine

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/sstark/doener/internal/job"
)

// isService reports whether systemd started this very process. A child of a
// service, such as a shell in a terminal, may inherit the variable.
func isService() bool {
	return os.Getenv("SYSTEMD_EXEC_PID") == strconv.Itoa(os.Getpid())
}

// settle is how old a question has to be. While the user is busy answering,
// one may lead to the next, and there is no need to point that out.
const settle = 20 * time.Second

// popups shows alerts and open questions on the desktop, each of them once, and
// all questions that are left after a restart. The desktop may come up later
// than the service.
func (e *Engine) popups(ctx context.Context) {
	shown := map[string]bool{}
	failed := false
	alert := "" // not shown yet
	for ctx.Err() == nil {
		err := e.popupAlerts(ctx, &alert)
		if err == nil {
			err = e.popup(ctx, shown, time.Now())
		}
		if err != nil && ctx.Err() == nil {
			if !failed {
				log.Printf("no desktop notification, will keep trying: %v", err)
			}
			failed = true
			sleep(ctx, 30*time.Second)
			continue
		}
		failed = false
		sleep(ctx, 5*time.Second)
	}
}

// popupAlerts keeps the alert in next if it can't be shown.
func (e *Engine) popupAlerts(ctx context.Context, next *string) error {
	for {
		if *next == "" {
			select {
			case *next = <-e.alerts:
			default:
				return nil
			}
		}
		// Critical ones stay until they are dismissed.
		if err := send(ctx, "doener", *next, "--urgency=critical"); err != nil {
			return err
		}
		*next = ""
	}
}

func (e *Engine) popup(ctx context.Context, shown map[string]bool, now time.Time) error {
	jobs, err := e.Store.List()
	if err != nil {
		return err
	}
	var fresh []*job.Job
	key := func(j *job.Job) string { return j.ID + j.Question.Asked.String() }
	for _, j := range jobs {
		if j.State == job.NeedsInput && j.Question != nil && now.Sub(j.Question.Asked) >= settle && !shown[key(j)] {
			fresh = append(fresh, j)
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	title := fresh[0].Name()
	body := firstLine(fresh[0].Question.Text) + "\n\ndoener answer " + fresh[0].ID
	if len(fresh) > 1 {
		title = fmt.Sprintf("%d open questions", len(fresh))
		body = ""
		for _, j := range fresh[:min(len(fresh), 5)] {
			body += "• " + j.Name() + "\n"
		}
		if len(fresh) > 5 {
			body += "…\n"
		}
		body += "\ndoener answer"
	}
	if err := send(ctx, title, body); err != nil {
		return err
	}
	for _, j := range fresh {
		shown[key(j)] = true
	}
	return nil
}

func send(ctx context.Context, title, body string, options ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// The body is markup.
	body = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(body)
	args := append(options, "--app-name=doener", "--icon=media-optical", "--", title, body)
	out, err := exec.CommandContext(ctx, "notify-send", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("notify-send: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
