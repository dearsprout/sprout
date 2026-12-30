// Package runtime runs leased work without interpreting product state.
package job

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

// Queue owns durable claims and fencing. Renew and RecordFailure must reject
// an obsolete generation; the scheduler never retries a rejected generation.
type Queue[W any] interface {
	Claim(context.Context, string, time.Duration) (W, error)
	Renew(context.Context, W, time.Duration) error
	RecordWorkFailure(context.Context, W) error
}

// IdleQueue can distinguish an empty queue from a temporarily blocked
// claim. Pending claims retain the short poll for recovery and lease expiry.
type IdleQueue interface {
	WorkChanges() <-chan struct{}
	HasPendingWork(context.Context) bool
}

type Scheduler[W any] struct {
	Queue                Queue[W]
	Execute              func(context.Context, W) error
	AfterSuccess         func(context.Context, W)
	NewOwner             func() string
	ID                   func(W) string
	Failures             func(W) int
	NoWork, LeaseLost    error
	Lease, Poll          time.Duration
	Workers, MaxFailures int
}

func (s Scheduler[W]) Run(ctx context.Context) error {
	var group sync.WaitGroup
	for range s.Workers {
		group.Go(func() { s.Worker(ctx, s.NewOwner()) })
	}
	group.Wait()
	return nil
}

func (s Scheduler[W]) Worker(ctx context.Context, owner string) {
	timer := time.NewTimer(s.Poll)
	timer.Stop()
	defer timer.Stop()
	idle, _ := s.Queue.(IdleQueue)
	backoff := s.Poll
	for ctx.Err() == nil {
		var wake <-chan struct{}
		if idle != nil {
			wake = idle.WorkChanges()
		}
		work, err := s.Queue.Claim(ctx, owner, s.Lease)
		operation := "claim"
		if err == nil {
			operation = "execute"
			backoff = s.Poll
			err = s.RunWork(ctx, work)
			if err == nil || errors.Is(err, s.LeaseLost) {
				continue
			}
			if ctx.Err() == nil && s.Failures(work) < s.MaxFailures {
				if recordErr := s.Queue.RecordWorkFailure(ctx, work); recordErr != nil && !errors.Is(recordErr, s.LeaseLost) {
					slog.WarnContext(ctx, "could not record work failure", "work_id", s.ID(work), telemetry.Failure(recordErr))
				}
			}
		}
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, s.NoWork) {
			backoff = s.Poll
			delay := s.Poll
			if idle != nil && !idle.HasPendingWork(ctx) {
				delay = 10 * time.Second
			}
			timer.Reset(delay)
		} else {
			wake = nil // Do not bypass the failure backoff.
			slog.WarnContext(ctx, "worker operation will retry", "operation", operation, "work_id", s.ID(work), telemetry.Failure(err), "retry_after", backoff)
			timer.Reset(backoff)
			backoff = (Backoff{Initial: s.Poll, Limit: 5 * time.Second}).Advance(backoff)
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-wake:
		}
	}
}

// RunWork propagates a lost lease as the cancellation cause and waits for the
// renewal goroutine before returning. The callback must use the supplied ctx.
func (s Scheduler[W]) RunWork(parent context.Context, work W) error {
	ctx, cancel := context.WithCancelCause(parent)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(s.Lease / 5)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := s.Queue.Renew(ctx, work, s.Lease); err != nil {
					cancel(err)
					return
				}
			}
		}
	}()
	err := s.Execute(ctx, work)
	cause := context.Cause(ctx)
	cancel(nil)
	<-stopped
	if cause != nil {
		return cause
	}
	if err == nil && s.AfterSuccess != nil {
		s.AfterSuccess(parent, work)
	}
	return err
}
