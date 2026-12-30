package job

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestPeriodicIsolationAndShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var blocked, fast, exited atomic.Int32
		var p Periodic
		p.Register(Check{Name: "blocked", Interval: time.Second, Run: func(ctx context.Context, _ time.Time) error {
			blocked.Add(1)
			<-ctx.Done()
			exited.Add(1)
			return ctx.Err()
		}})
		p.Register(Check{Name: "fast", Interval: time.Second, Run: func(context.Context, time.Time) error {
			if fast.Add(1) == 1 {
				return errors.New("first check failed")
			}
			return nil
		}})
		done := make(chan struct{})
		go func() { p.Run(ctx); close(done) }()
		time.Sleep(3500 * time.Millisecond)
		synctest.Wait()
		if blocked.Load() != 1 || fast.Load() != 4 {
			t.Fatal(blocked.Load(), fast.Load())
		}
		cancel()
		<-done
		if exited.Load() != 1 {
			t.Fatal("returned before cancellation drained")
		}
	})
}

func TestPeriodicTimeoutAndDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var calls atomic.Int32
		var p Periodic
		p.Register(Check{Name: "slow", Interval: time.Second, Timeout: 2 * time.Second, AfterCompletion: true, Run: func(ctx context.Context, _ time.Time) error {
			calls.Add(1)
			<-ctx.Done()
			return ctx.Err()
		}})
		go p.Run(ctx)
		time.Sleep(5500 * time.Millisecond)
		synctest.Wait()
		if calls.Load() != 2 {
			t.Fatal(calls.Load())
		}
	})
}

func TestRestoreBackoff(t *testing.T) {
	b := Backoff{Initial: 30 * time.Minute, Limit: 6 * time.Hour}
	last := time.Now()
	for n, d := range []int{0, 30, 60, 120, 240, 360, 360} {
		if got := b.Restore(last, n).Sub(last); got != time.Duration(d)*time.Minute {
			t.Fatalf("%d: %v", n, got)
		}
	}
}
