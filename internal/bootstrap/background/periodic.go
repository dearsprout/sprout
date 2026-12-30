package background

import (
	"context"
	"errors"
	"log/slog"
	"time"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	sqlitepkg "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/features/connectors"
	"github.com/dearsprout/sprout/internal/features/feed"
	"github.com/dearsprout/sprout/internal/features/goals"
	"github.com/dearsprout/sprout/internal/features/ideas"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/shared/quota"
)

func Periodic(store *sqlitepkg.Store, files *fileexec.Service, models func() []string, log *slog.Logger, catalog connectors.Directory, ready func(context.Context, string) bool, resumeInstalls func(context.Context) error) *job.Periodic {
	p := &job.Periodic{Log: log}
	const timeout = 3 * time.Second
	p.Register(job.Check{Name: "schedules", Interval: time.Second, Timeout: timeout, Watch: store.Changes.Schedule.Watch, Next: store.NextSchedule, Run: store.Tick})
	p.Register(job.Check{Name: "installations", Watch: store.Changes.Waits.Watch, Next: store.NextConnectorCheck, Interval: time.Second, Timeout: timeout, Run: func(ctx context.Context, _ time.Time) error {
		return resumeInstalls(ctx)
	}})
	p.Register(job.Check{Name: "connectors", Watch: store.Changes.Waits.Watch, Next: store.NextConnectorCheck, Interval: time.Second, Timeout: 10 * time.Second, Run: func(ctx context.Context, _ time.Time) error {
		return connectors.ResumeCards(ctx, store, catalog, ready)
	}})
	for role, check := range map[string]job.Check{
		"feed":             feed.Check(models, store.TickFeed),
		"goal_bookkeeping": goals.Check(models, store.TickGoalBookkeeping),
		"proactivity":      proactivity.Check(models, store.TickProactivityAt),
		"ideas":            ideas.Check(models, store.TickIdeasAt),
	} {
		if role == "feed" {
			check.Watch = store.Changes.Feed.Watch
			// Feed windows change at civil minute boundaries.
			check.Next = func(_ context.Context, at time.Time) (time.Time, error) {
				return at.Truncate(time.Minute).Add(time.Minute), nil
			}
		}
		run := check.Run
		check.Run = func(ctx context.Context, now time.Time) error {
			if !quota.Available(ctx, role) {
				return nil
			}
			return run(ctx, now)
		}
		p.Register(check)
	}
	// Reuse the upload maintenance loop. A cancelled sweep can resume from
	// committed prefixes on the next tick or after a restart.
	var nextSweep time.Time
	p.Register(job.Check{Name: "uploads", Interval: time.Minute, Timeout: time.Minute, Run: func(ctx context.Context, now time.Time) error {
		upload, cancel := context.WithTimeout(ctx, timeout)
		err := store.PruneUploads(upload, now)
		cancel()
		if now.Before(nextSweep) {
			return err
		}
		// Leave time for the log and image sweeps even during the initial backlog.
		receipts, stop := context.WithTimeout(ctx, 20*time.Second)
		n, receiptErr := store.CompactCallReceipts(receipts, now)
		stop()
		if n > 0 && log != nil {
			log.InfoContext(ctx, "compacted call receipts", "count", n)
		}
		n, runErr := store.PruneRunItems(ctx, now)
		if n > 0 && log != nil {
			log.InfoContext(ctx, "pruned run items", "count", n)
		}
		n, imageErr := files.PruneModelImages(ctx, now, store.VisitModelImages)
		if n > 0 && log != nil {
			log.InfoContext(ctx, "pruned model images", "count", n)
		}
		if runErr == nil {
			nextSweep = now.Add(24 * time.Hour)
		}
		return errors.Join(err, receiptErr, runErr, imageErr)
	}})
	p.Register(job.Check{Name: "app-capabilities", Watch: store.Changes.Schedule.Watch, Next: store.NextAppSchedule, Interval: time.Second, Timeout: 190 * time.Second, Run: store.TickDynamicCapabilities})
	return p
}
