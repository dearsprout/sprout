package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	connectorstore "github.com/dearsprout/sprout/internal/adapters/sqlite/connector"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type connectorResearchFixture struct {
	s     *sqlite.Store
	ctx   context.Context
	owner transaction.ConnectorResearchOwner
	job   connectorcontract.SyncJob
	claim connectorstore.ConnectorSyncClaim
	page  connectorcontract.SyncPage
}

func newConnectorResearchFixture(t *testing.T) connectorResearchFixture {
	t.Helper()
	s, ctx := sqltest.Database(t)
	setObservationMorning(t, s)
	_, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	owner, err := s.ConnectorResearchOwner(ctx)
	sqltest.Require(t, err)
	d := strings.Repeat("a", 64)
	job := connectorcontract.SyncJob{ConnectorID: "fixture", AccountID: "account", Generation: 1, Plan: d, FetchKind: "sync-calendar", Cadence: time.Hour}
	sqltest.Require(t, s.ConfigureConnectorSync(ctx, []connectorcontract.SyncJob{job}))
	claim, err := s.ClaimConnectorSync(ctx, []string{d})
	sqltest.Require(t, err)
	a := connectorcontract.SyncAuthorization{ConnectorID: job.ConnectorID, AccountID: job.AccountID, Generation: job.Generation, Plan: d, MethodID: "events.list", PermissionRevision: d, ScopeDigest: d, PolicyDigest: d}
	return connectorResearchFixture{s, ctx, owner, job, claim, connectorcontract.SyncPage{Cursor: "one", Authorization: &a, Observations: []connectorcontract.SyncObservation{{ID: "event1", Evidence: json.RawMessage(`{"text":"first"}`)}}}}
}

func (f connectorResearchFixture) read(t *testing.T, plans []string) []proactivitydata.ConnectorSource {
	t.Helper()
	var sources []proactivitydata.ConnectorSource
	sqltest.Require(t, f.s.Write(f.ctx, func(tx *common.Tx) error {
		var err error
		sources, err = transaction.ReadConnectorResearchSources(f.ctx, tx, f.owner.SessionID, plans, time.Now())
		return err
	}))
	return sources
}

func (f connectorResearchFixture) current(t *testing.T, sid string, plans []string, sources []proactivitydata.ConnectorSource) bool {
	t.Helper()
	var yes bool
	sqltest.Require(t, f.s.Write(f.ctx, func(tx *common.Tx) error {
		var err error
		yes, err = transaction.ConnectorResearchSourcesCurrent(f.ctx, tx, sid, plans, sources, time.Now())
		return err
	}))
	return yes
}

func TestConnectorResearchVersionLedger(t *testing.T) {
	f := newConnectorResearchFixture(t)
	plans := []string{f.job.Plan}
	// Legacy writes preserve their original behavior but cannot authorize research.
	legacy := f.page
	legacy.Authorization = nil
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "", legacy))
	if len(f.read(t, plans)) != 0 {
		t.Fatal("legacy cache promoted")
	}
	f.page.Cursor = "two"
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "one", f.page, f.owner))
	first := f.read(t, plans)
	if len(first) != 1 || !f.current(t, f.owner.SessionID, plans, first) {
		t.Fatal("new source unavailable")
	}
	f.page.Cursor = "three"
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "two", f.page, f.owner))
	again := f.read(t, plans)
	if first[0].ID != again[0].ID || !first[0].ObservedAt.Equal(again[0].ObservedAt) {
		t.Fatal("same content changed fact")
	}
	f.page.Cursor = "four"
	f.page.Observations[0].Evidence = json.RawMessage(`{"text":"second"}`)
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "three", f.page, f.owner))
	latest := f.read(t, plans)
	if latest[0].ID == first[0].ID || f.current(t, f.owner.SessionID, plans, first) {
		t.Fatal("superseded source accepted")
	}
	var old string
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT evidence_json->>'text' FROM connector_sync_observations`).Scan(&old))
	if old != "first" {
		t.Fatal("original observation overwritten")
	}
	var count int
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM connector_research_sources`).Scan(&count))
	if count != 2 {
		t.Fatal(count)
	}
	if len(f.read(t, nil)) != 0 || f.current(t, f.owner.SessionID, nil, latest) || f.current(t, "other-session", plans, latest) {
		t.Fatal("unconfigured or cross-session source accepted")
	}
	// Authorization changes retain a separate version even for identical evidence.
	f.page.Authorization.PolicyDigest = strings.Repeat("b", 64)
	f.page.Cursor = "five"
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "four", f.page, f.owner))
	if f.current(t, f.owner.SessionID, plans, latest) {
		t.Fatal("old authorization retained")
	}
	newest := f.read(t, plans)
	if _, err := f.s.Pool.ExecContext(f.ctx, `UPDATE connector_research_sources SET protected_evidence_json='{}'`); err == nil {
		t.Fatal("immutable original evidence changed")
	}
	sqltest.Require(t, f.s.Write(f.ctx, func(tx *common.Tx) error {
		future := time.Now().Add(8 * 24 * time.Hour)
		items, err := transaction.ReadConnectorResearchSources(f.ctx, tx, f.owner.SessionID, plans, future)
		if err != nil {
			return err
		}
		current, err := transaction.ConnectorResearchSourcesCurrent(f.ctx, tx, f.owner.SessionID, plans, newest, future)
		if len(items) != 0 || current {
			t.Fatal("expired ledger source accepted")
		}
		return err
	}))
}

func TestConnectorResearchOwnerABAFences(t *testing.T) {
	for _, kind := range []string{"followups", "primary", "archive"} {
		t.Run(kind, func(t *testing.T) {
			f := newConnectorResearchFixture(t)
			sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "", f.page, f.owner))
			old := f.read(t, []string{f.job.Plan})
			var err error
			switch kind {
			case "followups":
				_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE session_settings SET settings_json=json_set(settings_json,'$.followups',json('false')) WHERE session_id=?1`, f.owner.SessionID)
				sqltest.Require(t, err)
				_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE session_settings SET settings_json=json_set(settings_json,'$.followups',json('true')) WHERE session_id=?1`, f.owner.SessionID)
			case "primary":
				b, e := f.s.CreateSession(f.ctx, chatdata.SessionInput{ID: recorderr.NewID(), Title: "B", Kind: chatdata.SessionSideChat})
				sqltest.Require(t, e)
				_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE session_settings SET is_primary=false WHERE session_id=?1`, f.owner.SessionID)
				sqltest.Require(t, err)
				_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE session_settings SET kind='chat',is_primary=true WHERE session_id=?1`, b.ID)
				sqltest.Require(t, err)
				_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE session_settings SET is_primary=false WHERE session_id=?1`, b.ID)
				sqltest.Require(t, err)
				_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE session_settings SET is_primary=true WHERE session_id=?1`, f.owner.SessionID)
			case "archive":
				_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE sessions SET archived_at=(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00') WHERE session_id=?1`, f.owner.SessionID)
				sqltest.Require(t, err)
				_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE sessions SET archived_at=NULL WHERE session_id=?1`, f.owner.SessionID)
			}
			sqltest.Require(t, err)
			current, e := f.s.ConnectorResearchOwner(f.ctx)
			sqltest.Require(t, e)
			if current.SessionID != f.owner.SessionID || current.Epoch <= f.owner.Epoch {
				t.Fatal("epoch did not advance")
			}
			if f.current(t, f.owner.SessionID, []string{f.job.Plan}, old) {
				t.Fatal("ABA resurrected source")
			}
			f.page.Cursor = "stale"
			if e = f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "one", f.page, f.owner); !errors.Is(e, recorderr.ErrConflict) {
				t.Fatalf("stale owner commit %v", e)
			}
			var cursor string
			sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT cursors_json->>'events.list' FROM connector_sync_accounts`).Scan(&cursor))
			if cursor != "one" {
				t.Fatal("stale commit advanced cursor")
			}
			sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "one", f.page, current))
		})
	}
}

func TestConnectorResearchAuthorizationLeaseAndGeneration(t *testing.T) {
	for _, kind := range []string{"authorization", "account", "method", "generation", "plan", "lease"} {
		t.Run(kind, func(t *testing.T) {
			f := newConnectorResearchFixture(t)
			switch kind {
			case "authorization":
				f.page.Authorization = nil
			case "account":
				f.page.Authorization.AccountID = "other"
			case "method":
				f.page.Authorization.MethodID = "other.list"
			case "generation":
				f.page.Authorization.Generation++
			case "plan":
				f.page.Authorization.Plan = strings.Repeat("b", 64)
			case "lease":
				_, err := f.s.Pool.ExecContext(f.ctx, `UPDATE connector_sync_accounts SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00')`)
				sqltest.Require(t, err)
			}
			if err := f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "", f.page, f.owner); err == nil {
				t.Fatal("invalid commit accepted")
			}
			var count int
			sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM connector_research_sources`).Scan(&count))
			if count != 0 {
				t.Fatal("partial source commit")
			}
		})
	}
	f := newConnectorResearchFixture(t)
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "", f.page, f.owner))
	sources := f.read(t, []string{f.job.Plan})
	sqltest.Require(t, f.s.FinishConnectorSync(f.ctx, f.claim, "complete"))
	f.job.Generation++
	f.job.Plan = strings.Repeat("b", 64)
	sqltest.Require(t, f.s.ConfigureConnectorSync(f.ctx, []connectorcontract.SyncJob{f.job}))
	if f.current(t, f.owner.SessionID, []string{strings.Repeat("a", 64)}, sources) {
		t.Fatal("old generation retained")
	}
}

func TestConnectorResearchIdeaWriterCompatibility(t *testing.T) {
	f := newConnectorResearchFixture(t)
	// Existing INSERT lists omit the additive field and retain their old constraint.
	_, err := f.s.Pool.ExecContext(f.ctx, `INSERT INTO ideas(idea_id,owner_session_id,idea_key,summary_json,detail_json,sections_json,source_refs_json,created_at)
 VALUES('legacy',?1,'legacy','{}','{}','{}',json_array('message'),(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00'))`, f.owner.SessionID)
	sqltest.Require(t, err)
	var sources string
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT connector_sources_json FROM ideas WHERE idea_id='legacy'`).Scan(&sources))
	if sources != "[]" {
		t.Fatal(sources)
	}
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "", f.page, f.owner))
	wire, err := json.Marshal(f.read(t, []string{f.job.Plan}))
	sqltest.Require(t, err)
	_, err = f.s.Pool.ExecContext(f.ctx, `INSERT INTO ideas(idea_id,owner_session_id,idea_key,summary_json,detail_json,sections_json,source_refs_json,created_at,connector_sources_json)
 VALUES('connector',?1,'connector','{}','{}','{}','[]',(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00'),?2)`, f.owner.SessionID, string(wire))
	sqltest.Require(t, err)
	_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE ideas SET connector_sources_json='[]' WHERE idea_id='connector'`)
	if err == nil {
		t.Fatal("published connector provenance mutable")
	}
	_, err = f.s.Pool.ExecContext(f.ctx, `INSERT INTO ideas(idea_id,owner_session_id,idea_key,summary_json,detail_json,sections_json,source_refs_json,created_at)
 VALUES('empty',?1,'empty','{}','{}','{}','[]',(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00'))`, f.owner.SessionID)
	if err == nil {
		t.Fatal("old empty-evidence writer accepted")
	}
}

func TestConnectorResearchBoundedReadAndExactReferences(t *testing.T) {
	f := newConnectorResearchFixture(t)
	for _, id := range []string{"event2", "event3", "event4", "event5"} {
		f.page.Observations = append(f.page.Observations, connectorcontract.SyncObservation{ID: id, Evidence: json.RawMessage(`{"text":"bounded"}`)})
	}
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "", f.page, f.owner))
	sources := f.read(t, []string{f.job.Plan})
	if len(sources) != 4 {
		t.Fatal(len(sources))
	}
	duplicate := []proactivitydata.ConnectorSource{sources[0], sources[0]}
	if f.current(t, f.owner.SessionID, []string{f.job.Plan}, duplicate) {
		t.Fatal("duplicate reference accepted")
	}
	sources[0].Excerpt = json.RawMessage(`{"text":"substituted"}`)
	if f.current(t, f.owner.SessionID, []string{f.job.Plan}, sources) {
		t.Fatal("reference content substitution accepted")
	}
	_, err := f.s.Pool.ExecContext(f.ctx, `UPDATE session_settings SET settings_json=json_set(settings_json,'$.followups',json('false')) WHERE session_id=?1`, f.owner.SessionID)
	sqltest.Require(t, err)
	owner, err := f.s.ConnectorResearchOwner(f.ctx)
	sqltest.Require(t, err)
	if owner.SessionID != "" {
		t.Fatal("disabled research owner eligible")
	}
	if len(f.read(t, []string{f.job.Plan})) != 0 {
		t.Fatal("disabled owner sources returned")
	}
}
