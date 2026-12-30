package job

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dearsprout/sprout/internal/shared/record"
)

type quietQueue struct {
	leaseQueue
	signal record.Signal
	claims atomic.Int32
}

func (q *quietQueue) WorkChanges() <-chan struct{}        { return q.signal.Watch() }
func (q *quietQueue) HasPendingWork(context.Context) bool { return false }
func (q *quietQueue) Claim(context.Context, string, time.Duration) (claim, error) {
	switch q.claims.Add(1) {
	case 2:
		// A commit can land after the empty scan and before Claim returns.
		q.signal.Notify()
	case 3:
		return claim{ID: "ready"}, nil
	}
	return claim{}, ErrNoWork
}

func TestWorkerSleepsWakesAndStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := &quietQueue{}
		done := make(chan struct{})
		executed := false
		scheduler := Scheduler[claim]{Queue: q, NoWork: ErrNoWork, Poll: 250 * time.Millisecond, Lease: time.Minute, Execute: func(context.Context, claim) error { executed = true; return nil }}
		go func() { scheduler.Worker(ctx, "test"); close(done) }()
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if got := q.claims.Load(); got != 1 {
			t.Fatalf("idle claims %d", got)
		}
		q.signal.Notify()
		synctest.Wait()
		if !executed || q.claims.Load() != 4 {
			t.Fatal("missed queue change")
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if q.claims.Load() != 5 {
			t.Fatal("missing fallback")
		}
		cancel()
		<-done
	})
}

func TestCheckDeadlineAndChangeRacingRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var signal record.Signal
		var p Periodic
		var due time.Time
		var calls atomic.Int32
		p.Register(Check{Name: "timed", Watch: signal.Watch, Interval: time.Second,
			Run: func(_ context.Context, now time.Time) error {
				if calls.Add(1) == 2 {
					signal.Notify()
				}
				return nil
			},
			Next: func(context.Context, time.Time) (time.Time, error) { return due, nil }})
		done := make(chan struct{})
		go func() { p.Run(ctx); close(done) }()
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatal(calls.Load())
		}
		due = time.Now().Add(2*wakeGap + 340*time.Millisecond)
		signal.Notify()
		time.Sleep(2 * wakeGap)
		synctest.Wait()
		if calls.Load() != 3 {
			t.Fatal(calls.Load())
		}
		time.Sleep(339 * time.Millisecond)
		synctest.Wait()
		if calls.Load() != 3 {
			t.Fatal("early", calls.Load())
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if calls.Load() != 4 {
			t.Fatal("late", calls.Load())
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if calls.Load() != 5 {
			t.Fatal("overdue entry busy loop or lost", calls.Load())
		}
		cancel()
		<-done
	})
}

type recoveringQueue struct {
	quietQueue
	renewals atomic.Int32
}

func (q *recoveringQueue) HasPendingWork(context.Context) bool { return true }
func (q *recoveringQueue) Claim(context.Context, string, time.Duration) (claim, error) {
	if q.claims.Add(1) == 2 {
		return claim{ID: "recovered"}, nil
	}
	return claim{}, ErrNoWork
}
func (q *recoveringQueue) Renew(context.Context, claim, time.Duration) error {
	q.renewals.Add(1)
	q.signal.Notify()
	return nil
}

func TestPendingClaimKeepsPollAndRenewsUntilShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := &recoveringQueue{}
		done := make(chan struct{})
		started := make(chan time.Time, 1)
		scheduler := Scheduler[claim]{Queue: q, NoWork: ErrNoWork, Poll: 250 * time.Millisecond, Lease: 5 * time.Second,
			Execute: func(ctx context.Context, _ claim) error {
				started <- time.Now()
				<-ctx.Done()
				return ctx.Err()
			}}
		start := time.Now()
		go func() { scheduler.Worker(ctx, "test"); close(done) }()
		if delay := (<-started).Sub(start); delay != scheduler.Poll {
			t.Fatalf("pending work retried after %v", delay)
		}
		time.Sleep(2500 * time.Millisecond)
		synctest.Wait()
		if q.claims.Load() != 2 || q.renewals.Load() != 2 {
			t.Fatalf("claims=%d renewals=%d", q.claims.Load(), q.renewals.Load())
		}
		cancel()
		<-done
		time.Sleep(10 * time.Second)
		if q.renewals.Load() != 2 {
			t.Fatal("lease renewed after shutdown")
		}
	})
}
