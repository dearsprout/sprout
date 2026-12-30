package integration_test

import (
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func TestConcurrentAutomaticAdmission(t *testing.T) {
	for _, kind := range []string{"proactivity", "goal_bookkeeping"} {
		t.Run(kind, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			setObservationMorning(t, s)
			p, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			sqltest.Require(t, s.SetSettings(ctx, p.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
			now := time.Now()
			proactiveMessage(t, s, p.ID, "fresh fact", now.Add(-15*time.Minute))
			check := s.TickProactivityAt
			if kind == "goal_bookkeeping" {
				check = s.TickGoalBookkeeping
			}
			start := make(chan struct{})
			results := make(chan error, 8)
			for range cap(results) {
				go func() { <-start; results <- check(ctx, []string{"fixture"}, now) }()
			}
			close(start)
			for range cap(results) {
				sqltest.Require(t, <-results)
			}
			var count int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_items WHERE kind=?", kind).Scan(&count))
			if count != 1 {
				t.Fatalf("admitted %d jobs", count)
			}
		})
	}
}
