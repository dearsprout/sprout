package integration_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

func TestDailyConcurrentAdmissionAndHandoff(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	forged := w
	forged.Kind = "ideas"
	if err := s.FinishIdeas(ctx, forged, p, data.Proposal{}, data.Selection{Reason: "quiet"}); err == nil {
		t.Fatal("chat lease accepted as daily lease")
	}
	snapshot, err := json.Marshal(prompt.Defaults())
	sqltest.Require(t, err)
	_, err = s.PinWorkPrompts(ctx, w, snapshot)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, "UPDATE work_executions SET failed_attempt_count=1 WHERE work_id=?", w.ID)
	sqltest.Require(t, err)
	daily := claimDaily(t, s, w)
	bound, err := s.WorkPrompts(ctx, daily.SessionID, daily.ID)
	sqltest.Require(t, err)
	if !bytes.Equal(snapshot, bound) || daily.Failures != 1 || daily.Model != w.Model {
		t.Fatal("handoff changed prompt revision, model or retry budget")
	}
	if _, err := s.TransferOpportunities(ctx, w); !errors.Is(err, job.ErrLease) {
		t.Fatal("duplicate transfer", err)
	}
	if _, err := s.Claim(ctx, "other", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatal("overlap", err)
	}
	sqltest.Require(t, s.FinishIdeas(ctx, daily, p, data.Proposal{}, data.Selection{Reason: "quiet"}))
	proactiveMessage(t, s, w.SessionID, "a new fact", p.ObservedAt.Add(time.Hour))
	chat, q := observationAt(t, s, p.ObservedAt.Add(4*time.Hour), true)
	sqltest.Require(t, s.FinishProactivity(ctx, chat, q, data.Proposal{}, data.Selection{Reason: "quiet", NextCheckAt: p.ObservedAt.Add(48 * time.Hour).Format(time.RFC3339)}))
	start := make(chan struct{})
	results := make(chan error, 16)
	for i := range cap(results) {
		check := s.TickIdeasAt
		if i%2 == 0 {
			check = s.TickProactivityAt
		}
		go func() { <-start; results <- check(ctx, []string{"fixture"}, p.ObservedAt.Add(24*time.Hour)) }()
	}
	close(start)
	for range cap(results) {
		sqltest.Require(t, <-results)
	}
	var count int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_items WHERE status IN ('running','queued')").Scan(&count))
	if count != 1 {
		t.Fatal(count)
	}
	next, err := s.Claim(ctx, "daily", time.Minute)
	sqltest.Require(t, err)
	if next.Kind != "ideas" {
		t.Fatal(next.Kind)
	}
}
