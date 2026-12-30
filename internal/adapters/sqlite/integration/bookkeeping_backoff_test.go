package integration_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

func TestBookkeepingProviderBackoffAcrossRestart(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	now := time.Now().UTC()
	proactiveMessage(t, s, session.ID, "有件事需要复核", now.Add(-time.Hour))
	tick := func(at time.Time) {
		t.Helper()
		sqltest.Require(t, s.TickGoalBookkeeping(ctx, []string{"fixture"}, at))
	}
	check := func(want int) time.Time {
		t.Helper()
		var seconds int
		var at time.Time
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT checked_at,backoff_seconds FROM goal_review_cursors WHERE session_id=?", session.ID).Scan(common.TimeInto(&at), &seconds))
		if seconds != want {
			t.Fatalf("backoff %d want %d", seconds, want)
		}
		return at
	}
	tick(now)
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.Error(w, "unavailable", 500)
	}))
	defer model.Close()
	worker := sqltest.NewRuntime(s, inference.Config{Endpoint: model.URL, Model: "fixture"}, nil, nil, nil, nil)
	run, stop := context.WithTimeout(ctx, 5*time.Second)
	done := make(chan error, 1)
	go func() { done <- worker.Run(run) }()
	for {
		var failed int
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_items WHERE kind='goal_bookkeeping' AND status='failed'").Scan(&failed))
		if failed == 1 || run.Err() != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	sqltest.Require(t, <-done)
	if calls.Load() != 1 {
		t.Fatal("unexpected provider retries", calls.Load())
	}
	check(60)
	s.Close()
	s, err = sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer s.Close()
	sqltest.Require(t, s.Migrate(ctx))
	for i, seconds := range []int{60, 120, 240, 480, 960, 1920, 3600, 3600} {
		at := check(seconds).Add(time.Duration(seconds) * time.Second)
		tick(at.Add(-time.Second))
		if _, err := s.Claim(ctx, "early", time.Minute); !errors.Is(err, job.ErrNoWork) {
			t.Fatalf("early claim %d: %v", seconds, err)
		}
		tick(at)
		w, err := s.Claim(ctx, "next", time.Minute)
		sqltest.Require(t, err)
		if i == 7 {
			l, err := s.LoadBookkeeping(ctx, w, at)
			sqltest.Require(t, err)
			if len(l.Messages) != 1 || l.Cursor != 0 {
				t.Fatal("lost unprocessed input")
			}
			sqltest.Require(t, s.CommitBookkeeping(ctx, w, l, nil))
			check(0)
			return
		}
		sqltest.Require(t, s.Finish(ctx, w, "", "goal bookkeeping unavailable"))
	}
}
