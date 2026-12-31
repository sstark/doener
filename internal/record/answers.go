package record

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Answers replies to a request instead of the service. If it returns nil, the
// service is asked after all.
type Answers func(Exchange) (*Exchange, error)

type answersKey struct{}

// WithAnswers has all requests with this context answered from a recording.
func WithAnswers(ctx context.Context, a Answers) context.Context {
	return context.WithValue(ctx, answersKey{}, a)
}

func answersOf(ctx context.Context) Answers {
	a, _ := ctx.Value(answersKey{}).(Answers)
	return a
}

// Wanted reports whether requests are recorded or replayed.
func Wanted(ctx context.Context) bool { return From(ctx) != nil || answersOf(ctx) != nil }

// Sleep waits between requests, but not for a recording.
func Sleep(ctx context.Context, d time.Duration) error {
	if answersOf(ctx) != nil {
		return ctx.Err()
	}
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (x *Exchange) response(req *http.Request) (*http.Response, error) {
	if x.Status == 0 {
		return nil, errors.New(x.Error)
	}
	r := &http.Response{StatusCode: x.Status, Status: fmt.Sprintf("%d %s", x.Status, http.StatusText(x.Status)), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{}, Body: io.NopCloser(strings.NewReader(x.Response)), ContentLength: int64(len(x.Response)), Request: req}
	for k, v := range x.Header {
		r.Header.Set(k, v)
	}
	return r, nil
}
