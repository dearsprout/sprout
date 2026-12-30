package web

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/shared/network"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

func TestSourceCooldownAndSuccessfulProbe(t *testing.T) {
	for _, tc := range []struct {
		name        string
		code        int
		retry, wait time.Duration
		want        string
	}{
		{"rate limit with header", 429, 11 * time.Second, 11 * time.Second, "rate_limited"},
		{"rate limit without header", 429, 0, time.Minute, "rate_limited"},
		{"busy", 503, 2 * time.Minute, 2 * time.Minute, "http_status"},
		{"bad response with header", 200, 12 * time.Second, 12 * time.Second, "invalid_response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now().UTC()
			now := start
			var calls atomic.Int32
			db := &memory{}
			src := source("news", func(ctx context.Context, q Query) ([]Result, error) {
				if calls.Add(1) == 1 {
					var retryAt time.Time
					if tc.retry > 0 {
						retryAt = start.Add(tc.retry)
					}
					q.onResponse(tc.code, retryAt, "")
					return nil, errors.New("provider response contains PRIVATE")
				}
				return []Result{{URL: "https://news.example/ok"}}, nil
			})
			s := Service{Sources: []Source{src}, Store: db, Now: func() time.Time { return now }}
			q := Query{Query: "research"}
			if _, err := s.Search(t.Context(), q); !errors.Is(err, ErrSearchUnavailable) {
				t.Fatal(err)
			}
			state := db.states["news"]
			if state.Failures != 1 || state.LastFailure != tc.want || state.LastHTTPStatus != tc.code || !state.LastFailureAt.Equal(start) || !state.OpenUntil.Equal(start.Add(tc.wait)) {
				t.Fatal(state)
			}
			now = start.Add(tc.wait - time.Nanosecond)
			if _, err := s.Search(t.Context(), q); !errors.Is(err, ErrSearchUnavailable) || calls.Load() != 1 {
				t.Fatal("early probe", err, calls.Load())
			}
			now = start.Add(tc.wait)
			if _, err := s.Search(t.Context(), q); err != nil || calls.Load() != 2 {
				t.Fatal(err, calls.Load())
			}
			state = db.states["news"]
			if state.Failures != 0 || !state.OpenUntil.IsZero() || state.LastFailure != tc.want || state.LastHTTPStatus != tc.code || !state.LastFailureAt.Equal(start) {
				t.Fatal(state)
			}
		})
	}
}

func TestConcurrentCompletionsCannotShortenRetryAfter(t *testing.T) {
	now := time.Now().UTC()
	var v State
	v.complete(now, &responseInfo{429, now.Add(2 * time.Minute), "120"}, errors.New("busy"))
	v.complete(now.Add(time.Second), nil, nil)
	v.complete(now.Add(2*time.Second), &responseInfo{503, now.Add(20 * time.Second), "20"}, errors.New("busy"))
	if !v.OpenUntil.Equal(now.Add(2*time.Minute)) || v.LastHTTPStatus != 503 {
		t.Fatal(v)
	}
	v.complete(now.Add(3*time.Second), nil, network.ErrDNS)
	if v.LastHTTPStatus != 0 || v.LastFailure != "dns" || !v.OpenUntil.Equal(now.Add(2*time.Minute)) {
		t.Fatal(v)
	}
}

func TestSourceFailureCategories(t *testing.T) {
	for err, want := range map[error]string{
		publicweb.ErrUnavailable: "network", network.ErrAddressBlocked: "blocked", publicweb.ErrLimited: "size_limit",
		context.DeadlineExceeded: "timeout", network.ErrProxy: "proxy", network.ErrTLS: "tls", errors.New("not logged"): "engine",
	} {
		if got := failureKind(0, err); got != want {
			t.Fatal(err, got, want)
		}
	}
}
