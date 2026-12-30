package integration_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/dearsprout/sprout/internal/features/ideas"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

// A successful sync can renew an unevaluated source after the retry window
// without changing its underlying evidence. Unlike a bare clock tick, this
// provides an observable recovery event; the source facts remain unevaluated.
func TestR15IndependentSourceRecoveryAfterCommittedFallback(t *testing.T) {
	f := newResolutionFixture(t, false)
	f.s.SetConnectorResearch(f.plans, func(_ context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		return a, connectorcontract.ErrUnavailable
	})
	p, err := resolveAfterTransientRetries(t, f)
	sqltest.Require(t, err)
	if len(p.ConnectorSources) != 0 {
		t.Fatal("fixture did not enter local fallback")
	}
	sqltest.Require(t, f.s.FinishProactivity(f.ctx, f.work, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "local facts evaluated; remote unavailable"}))
	f.s.SetConnectorResearch(f.plans, allowResolutionSource)
	// Restoring a provider in memory is not an observable host event.
	_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE proactivity_checks SET checked_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-241 minutes') || '000000+00:00')`)
	sqltest.Require(t, err)
	sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
	var quietWork string
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT work_id FROM proactivity_checks WHERE session_id=?1`, f.work.SessionID).Scan(&quietWork))
	if quietWork != f.work.ID {
		t.Fatal("bare time/provider change retried old facts")
	}
	var beforeVerified, afterVerified string
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT verified_at FROM connector_research_sources WHERE account_id=?1`, f.job.AccountID).Scan(&beforeVerified))
	page := f.page
	page.Cursor = "recovered-same-evidence"
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "one", page, f.owner))
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT verified_at FROM connector_research_sources WHERE account_id=?1`, f.job.AccountID).Scan(&afterVerified))
	if beforeVerified == afterVerified {
		t.Fatal("fixture did not record successful sync renewal")
	}
	_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE proactivity_checks SET checked_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-241 minutes') || '000000+00:00')`)
	sqltest.Require(t, err)
	sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
	var workID string
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT work_id FROM proactivity_checks WHERE session_id=?1`, f.work.SessionID).Scan(&workID))
	if workID == f.work.ID {
		t.Fatal("recovered unevaluated source facts permanently suppressed after transient fallback")
	}
	work, err := f.s.Claim(f.ctx, "independent-recovered", time.Minute)
	sqltest.Require(t, err)
	if work.ID != workID {
		t.Fatal("recovery work not claimable")
	}
	fresh, err := f.s.ProactivePacket(f.ctx, work)
	sqltest.Require(t, err)
	resolved, err := f.s.ResolveProactiveSources(f.ctx, work, fresh)
	sqltest.Require(t, err)
	if len(resolved.ConnectorSources) != 2 || resolved.ConnectorResolution.NoNewFacts {
		t.Fatal("renewal admitted work but lost newly recovered facts")
	}
	sqltest.Require(t, f.s.FinishProactivity(f.ctx, work, resolved, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "recovered facts evaluated"}))
	page.Cursor = "evaluated-same-evidence-renewal"
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "recovered-same-evidence", page, f.owner))
	_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE proactivity_checks SET checked_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-241 minutes') || '000000+00:00')`)
	sqltest.Require(t, err)
	sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT work_id FROM proactivity_checks WHERE session_id=?1`, f.work.SessionID).Scan(&quietWork))
	if quietWork != work.ID {
		t.Fatal("already evaluated renewal caused duplicate work")
	}
}

func TestR15IndependentDynamicReceiptAndUserStateSurviveReplay(t *testing.T) {
	s, _, id, input := sqltest.CompletionIdeaFixture(t, ideas.DynamicBuild)
	ctx := t.Context()
	execution, err := s.ExecuteIdea(ctx, id, input)
	sqltest.Require(t, err)
	execution = sqltest.CompleteIdeaBuild(t, s, ctx, execution)
	publication, err := s.DynamicPublication(ctx, execution.App.ID)
	sqltest.Require(t, err)
	initial, err := s.QueryDynamicApp(ctx, execution.App.ID, publication.Version, dynamicdata.Call{Name: "list_items"})
	sqltest.Require(t, err)
	var data struct {
		Items     []json.RawMessage `json:"items"`
		Completed int               `json:"completed"`
	}
	sqltest.Require(t, json.Unmarshal(initial.Data, &data))
	if len(data.Items) != 0 || data.Completed != 0 || initial.Revision != 1 {
		t.Fatalf("verification probe contaminated user initial state: %s revision=%d", initial.Data, initial.Revision)
	}
	var proof string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT receipt_json FROM idea_completion_receipts WHERE execution_id=?1`, execution.ID).Scan(&proof))
	_, created, err := s.ActOnDynamicApp(ctx, execution.App.ID, publication.Version, dynamicdata.Call{Name: "add_item", ID: "independent-real-user", Args: json.RawMessage(`{"title":"real user data"}`)})
	sqltest.Require(t, err)
	if !created {
		t.Fatal("user action not committed")
	}
	sqltest.Require(t, s.Migrate(ctx))
	replay, err := s.ExecuteIdea(ctx, id, input)
	sqltest.Require(t, err)
	if !sqltest.SameCompletionExecution(execution, replay) {
		t.Fatal("replay changed receipt")
	}
	after, err := s.QueryDynamicApp(ctx, execution.App.ID, publication.Version, dynamicdata.Call{Name: "list_items"})
	sqltest.Require(t, err)
	sqltest.Require(t, json.Unmarshal(after.Data, &data))
	if len(data.Items) != 1 || after.Revision != 2 {
		t.Fatalf("replay overwrote user state: %s revision=%d", after.Data, after.Revision)
	}
	var proofAfter string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT receipt_json FROM idea_completion_receipts WHERE execution_id=?1`, execution.ID).Scan(&proofAfter))
	if proofAfter != proof {
		t.Fatal("replay changed historical completion proof")
	}
}

// Reinitializing the native SQLite schema must preserve all output kinds.
// Existing execution/output rows are synthetic; no historical user data is read.
func TestR15IndependentCurrentSchemaPreservesOutputRows(t *testing.T) {
	for _, kind := range []string{"markdown", ideas.StaticBuild, ideas.DynamicBuild} {
		t.Run(kind, func(t *testing.T) {
			s, _, id, input := sqltest.CompletionIdeaFixture(t, kind)
			ctx := t.Context()
			original, err := s.ExecuteIdea(ctx, id, input)
			sqltest.Require(t, err)
			original = sqltest.CompleteIdeaBuild(t, s, ctx, original)
			sqltest.Require(t, s.Migrate(ctx))
			tables := []string{"idea_executions", "session_resources", "artifacts", "apps", "app_publications", "messages", "session_events", "ideas", "idea_completion_receipts"}
			var receiptCount int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM idea_completion_receipts`).Scan(&receiptCount))
			before := map[string]string{}
			for _, table := range tables {
				value := string(sqltest.SnapshotRows(t, s, ctx, `SELECT * FROM `+table))
				before[table] = value
			}
			sqltest.Require(t, s.Migrate(ctx))
			sqltest.Require(t, s.Migrate(ctx))
			for _, table := range tables {
				value := string(sqltest.SnapshotRows(t, s, ctx, `SELECT * FROM `+table))
				if value != before[table] {
					t.Fatalf("current schema initialization rewrote rows in %s", table)
				}
			}
			replay, err := s.ExecuteIdea(ctx, id, input)
			sqltest.Require(t, err)
			if !sqltest.SameCompletionExecution(original, replay) {
				t.Fatal("same-schema restart changed the current execution receipt")
			}
			var n int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM idea_completion_receipts`).Scan(&n))
			if n != receiptCount {
				t.Fatal("replay manufactured duplicate verification")
			}
		})
	}
}
