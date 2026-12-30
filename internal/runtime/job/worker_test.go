package job

import (
	"context"
	"errors"
	"testing"
	"time"
)

type claim struct {
	ID       string
	Failures int
}
type leaseQueue struct {
	renew   error
	renewed chan struct{}
}

func (q *leaseQueue) Claim(context.Context, string, time.Duration) (claim, error) {
	return claim{ID: "work"}, nil
}
func (q *leaseQueue) Renew(context.Context, claim, time.Duration) error {
	close(q.renewed)
	return q.renew
}
func (q *leaseQueue) RecordWorkFailure(context.Context, claim) error { return nil }

func TestLostLeaseCancelsExecutionAndCannotPublishSuccess(t *testing.T) {
	lost := errors.New("obsolete generation")
	q := &leaseQueue{renew: lost, renewed: make(chan struct{})}
	returned := make(chan struct{})
	s := Scheduler[claim]{Queue: q, Lease: 5 * time.Millisecond, Execute: func(ctx context.Context, _ claim) error {
		defer close(returned)
		<-ctx.Done()
		if !errors.Is(context.Cause(ctx), lost) {
			t.Errorf("wrong cause %v", context.Cause(ctx))
		}
		return nil // Handler could finish at the same time the fencing claim expires.
	}, AfterSuccess: func(context.Context, claim) { t.Error("published after losing claim") }}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := s.RunWork(ctx, claim{}); !errors.Is(err, lost) {
		t.Fatalf("lost fencing cause: %v", err)
	}
	select {
	case <-returned:
	default:
		t.Fatal("returned before handler completed")
	}
}

func TestRouterRejectsUnknownKindsAndRespectsCancellation(t *testing.T) {
	r := NewRouter(func(w string) string { return w }, nil)
	calls := 0
	r.Register("registered", func(context.Context, string) error { calls++; return nil })
	if err := r.Execute(t.Context(), "missing"); err == nil {
		t.Fatal("missing handler accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Execute(ctx, "registered"); !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatal("dispatch on cancelled work")
	}
	if err := r.Execute(t.Context(), "registered"); err != nil || calls != 1 {
		t.Fatal("registered dispatch failed")
	}
}
