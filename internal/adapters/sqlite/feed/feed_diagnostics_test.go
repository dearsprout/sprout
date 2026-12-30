package feed_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestFeedDiagnosticsHTTPKeepsWarningsSeparateFromOutcome(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	run, err := s.SubmitFeedRun(ctx, feeddata.RunRequest{SessionID: primary.ID, Instruction: "fixture", Model: "fixture"})
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `INSERT INTO work_records VALUES(?1,'feed','{"feed":{"warnings":["taste_preparation_failed","search_unavailable"]}}')`, run.ID)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE feed_runs SET terminal_reason='search_unavailable' WHERE work_id=?1`, run.ID)
	sqltest.Require(t, err)
	var runs []feeddata.Run
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, server.New(s, server.Config{}), http.MethodGet, "/api/v1/feed/runs", "", 200), &runs))
	if len(runs) != 1 || runs[0].ID != run.ID {
		t.Fatal(runs)
	}
	got := runs[0]
	if got.TerminalReason != "search_unavailable" || !slices.Equal(got.Warnings, []string{"taste_preparation_failed", "search_unavailable"}) {
		t.Fatal(got)
	}
}

func TestFeedBrowserEmptySettlementPreservesCaptchaAndWarnings(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	run, err := s.SubmitFeedRun(ctx, feeddata.RunRequest{SessionID: primary.ID, Instruction: "fixture", Model: "fixture"})
	sqltest.Require(t, err)
	work := sqltest.LeaseFeed(t, s, run)
	plan, err := s.FeedEditorialPlan(ctx, work)
	sqltest.Require(t, err)
	warnings := []string{"captcha", "approval_unavailable", "site_error"}
	sqltest.SaveScopedEditorialCheckpoint(t, s, work, plan, map[string]any{"terminalReason": "captcha", "warnings": warnings})
	sqltest.Require(t, s.Finish(ctx, work, `{"drafts":[]}`, ""))
	var runs []feeddata.Run
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, server.New(s, server.Config{}), http.MethodGet, "/api/v1/feed/runs", "", 200), &runs))
	if len(runs) != 1 || runs[0].ID != run.ID {
		t.Fatal(runs)
	}
	got := runs[0]
	if got.State != "empty" || got.TerminalReason != "captcha" || !slices.Equal(got.Warnings, warnings) || len(got.PostIDs) != 0 {
		t.Fatal(got)
	}
}
