package job

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

// Decision describes eligibility at a snapshot. Next is the earliest known
// time boundary. External changes may invalidate it at the next poll.
type Decision struct {
	Admit  bool
	Reason string
	Next   time.Time
}

// Backoff can be restored from either a persisted delay or a terminal history.
type Backoff struct{ Initial, Limit time.Duration }

func (b Backoff) Advance(previous time.Duration) time.Duration {
	if previous >= b.Limit/2+b.Limit%2 {
		return b.Limit
	}
	return min(b.Limit, max(b.Initial, previous*2))
}

func (b Backoff) Restore(last time.Time, failures int) time.Time {
	var delay time.Duration
	for ; failures > 0 && delay < b.Limit; failures-- {
		delay = b.Advance(delay)
	}
	return last.Add(delay)
}

const wakeGap = 200 * time.Millisecond

// Check always reads its durable state on entry, including the initial run.
// A successful check can submit work to the existing queue. No execution
// state or retry budget is owned by the timer.
type Check struct {
	Name              string
	Interval, Timeout time.Duration
	AfterCompletion   bool
	Run               func(context.Context, time.Time) error
	// Watch is armed before Run. Next supplies the earliest durable deadline.
	// Zero means no known deadline. Interval remains the retry interval.
	Watch func() <-chan struct{}
	Next  func(context.Context, time.Time) (time.Time, error)
}

// Periodic is assembled before Run. A single synchronous loop per key
// coalesces missed ticks and keeps unrelated checks independently cancellable.
type Periodic struct {
	Log    *slog.Logger
	checks map[string]Check
}

func (p *Periodic) Register(c Check) {
	if c.Name == "" || c.Interval <= 0 || c.Timeout < 0 || c.Run == nil {
		panic("invalid periodic check")
	}
	if p.checks == nil {
		p.checks = make(map[string]Check)
	}
	if _, ok := p.checks[c.Name]; ok {
		panic("duplicate periodic check: " + c.Name)
	}
	p.checks[c.Name] = c
}

func (p *Periodic) Run(ctx context.Context) {
	var group sync.WaitGroup
	for _, check := range p.checks {
		group.Go(func() {
			timer := time.NewTimer(check.Interval)
			defer timer.Stop()
			nextTick := time.Now()
			for ctx.Err() == nil {
				attempt, cancel := ctx, func() {}
				if check.Timeout > 0 {
					attempt, cancel = context.WithTimeout(ctx, check.Timeout)
				}
				var wake <-chan struct{}
				if check.Watch != nil {
					wake = check.Watch()
				}
				start := time.Now()
				err := check.Run(attempt, start)
				var next time.Time
				if err == nil && check.Next != nil {
					next, err = check.Next(attempt, start)
				}
				cancel()
				if err != nil && ctx.Err() == nil {
					log := p.Log
					if log == nil {
						log = slog.Default()
					}
					log.WarnContext(ctx, "periodic check failed", "check", check.Name, telemetry.FailureAt("periodic.run", err))
				}
				switch {
				case check.Watch != nil && err == nil:
					// Re-read even in the absence of notifications. A due row which
					// remains blocked must not turn the loop into a busy retry.
					delay := 15 * time.Second
					if !next.IsZero() {
						if next.After(start) {
							delay = min(delay, time.Until(next))
						} else {
							delay = check.Interval
						}
					}
					timer.Reset(delay)
				case check.AfterCompletion || check.Watch != nil:
					wake = nil
					timer.Reset(check.Interval)
				default:
					nextTick = nextTick.Add(check.Interval)
					if behind := time.Since(nextTick); behind >= check.Interval {
						nextTick = nextTick.Add(behind / check.Interval * check.Interval)
					}
					timer.Reset(time.Until(nextTick))
				}
				select {
				case <-ctx.Done():
					return
				case <-timer.C:
				case <-wake:
					// One pass covers a burst of commits. The gap also bounds a
					// check whose own writes wake it again.
					select {
					case <-ctx.Done():
						return
					case <-time.After(wakeGap):
					}
				}
			}
		})
	}
	group.Wait()
}
