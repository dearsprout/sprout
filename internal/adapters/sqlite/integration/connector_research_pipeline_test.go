package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type connectorPipelineFixture struct {
	connectorResearchFixture
	allowed   atomic.Bool
	calls     atomic.Int64
	work      workdata.Work
	packet    proactivitydata.Packet
	proposal  proactivitydata.Proposal
	selection proactivitydata.Selection
}

func newConnectorPipelineFixture(t *testing.T, omitConnectorCitations bool, extra ...connectorcontract.SyncObservation) *connectorPipelineFixture {
	t.Helper()
	f := &connectorPipelineFixture{connectorResearchFixture: newConnectorResearchFixture(t)}
	f.allowed.Store(true)
	f.s.SetConnectorResearch([]string{f.job.Plan}, func(_ context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		f.calls.Add(1)
		if !f.allowed.Load() {
			return connectorcontract.SyncAuthorization{}, connectorcontract.ErrPermissionDenied
		}
		return a, nil
	})
	f.page.Observations[0].Evidence = json.RawMessage(`{"text":"private-fixture-fact: two calendar options are available"}`)
	f.page.Observations = append(f.page.Observations, extra...)
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "", f.page, f.owner))
	var messageID string
	if omitConnectorCitations {
		messageID = proactiveMessage(t, f.s, f.owner.SessionID, "Prepare a comparison of the options.", time.Now().Add(-20*time.Minute))
	}
	sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
	var err error
	f.work, err = f.s.Claim(f.ctx, "fixture", time.Minute)
	sqltest.Require(t, err)
	if f.work.Kind != proactivitydata.WorkKind {
		t.Fatalf("connector fact did not trigger research: %+v", f.work)
	}
	snapshot, err := json.Marshal(prompt.Defaults())
	sqltest.Require(t, err)
	_, err = f.s.PinWorkPrompts(f.ctx, f.work, snapshot)
	sqltest.Require(t, err)
	f.packet, err = f.s.ProactivePacket(f.ctx, f.work)
	sqltest.Require(t, err)
	found := false
	for _, source := range f.packet.ConnectorSources {
		found = found || strings.Contains(string(source.Excerpt), "private-fixture-fact")
	}
	if len(f.packet.ConnectorSources) != 1+len(extra) || !found {
		t.Fatal("authorized protected evidence missing from packet")
	}
	if !omitConnectorCitations && (len(f.packet.Messages) != 0 || f.packet.UserContext != nil && f.packet.UserContext.Memory != "") {
		t.Fatal("source-only admission depended on user context")
	}
	sqltest.Require(t, f.s.ValidateProactiveSources(f.ctx, f.work, f.packet))
	idea := sqltest.PersonalizedFixture()
	idea.Key = "connector-private-idea"
	idea.Detail.Title = "Private fixture comparison"
	idea.EvidenceMessageIDs = nil
	idea.EvidenceConnectorIDs = []string{f.packet.ConnectorSources[0].ID}
	opportunity := proactivitydata.Opportunity{Key: "connector:private-offer", Kind: "offer", Text: "private-fixture-draft: I prepared the calendar comparison.", Reason: "A newly authorized fixture observation.", EvidenceConnectorIDs: []string{f.packet.ConnectorSources[0].ID}, ExpiresAt: time.Now().Add(time.Hour)}
	if omitConnectorCitations {
		opportunity.EvidenceConnectorIDs = nil
		opportunity.Evidence = []proactivitydata.Citation{{MessageID: messageID, Quote: "Prepare a comparison of the options."}}
		idea.EvidenceConnectorIDs = nil
		idea.EvidenceMessageIDs = []string{messageID}
	}
	idea = reviewedLegacyIdea(t, idea)
	acceptLegacyDelivery(t, f.s)
	f.proposal = proactivitydata.Proposal{Opportunities: []proactivitydata.Opportunity{opportunity}, Ideas: []ideasdata.Proposal{idea}}
	f.selection = proactivitydata.Selection{Keys: []string{opportunity.Key}, IdeaKeys: []string{idea.Key}, Reason: "Useful grounded fixture results."}
	return f
}

func (f *connectorPipelineFixture) selectedCheckpoint(t *testing.T) json.RawMessage {
	t.Helper()
	assessments := []ideasdata.Assessment{}
	for _, proposal := range f.proposal.Ideas {
		sqltest.Require(t, ideas.CheckReview(t.Context(), proposal))
		assessments = append(assessments, *proposal.Review)
	}
	raw, err := json.Marshal(map[string]any{"version": 8, "packet": f.packet, "proposal": f.proposal, "selection": f.selection, "researchStatus": "complete", "ideaReview": map[string]any{"version": 1, "complete": true, "initial": assessments}, "localStage": "complete", "localReports": map[string]any{}, "preparation": map[string]any{"version": 1, "rawPreparation": map[string]any{}}, "ideaPreparation": map[string]any{"version": 1, "rawPreparation": map[string]any{}}})
	sqltest.Require(t, err)
	return raw
}

func (f *connectorPipelineFixture) finish(t *testing.T) {
	t.Helper()
	f.work = claimDaily(t, f.s, f.work)
	sqltest.Require(t, f.s.FinishIdeas(f.ctx, f.work, f.packet, f.proposal, f.selection))
}

func (f *connectorPipelineFixture) messages(t *testing.T) int {
	t.Helper()
	items, e := f.s.Messages(f.ctx, f.owner.SessionID, 100)
	sqltest.Require(t, e)
	count := 0
	for _, m := range items {
		if m.Role == "assistant" {
			count++
		}
	}
	return count
}

func (f *connectorPipelineFixture) assertSavedSources(t *testing.T) {
	t.Helper()
	for _, table := range []string{"proactivity_opportunities", "ideas"} {
		var refs []proactivitydata.ConnectorSource
		sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT connector_sources_json FROM `+table).Scan(common.JsonInto(&refs)))
		if len(refs) != 1 || refs[0].ID != f.packet.ConnectorSources[0].ID {
			t.Fatalf("%s omitted observed private source", table)
		}
	}
}

func (f *connectorPipelineFixture) assertResearchIsolation(t *testing.T) {
	t.Helper()
	sqltest.Require(t, f.s.Write(f.ctx, func(tx *common.Tx) error {
		packet, err := transaction.ScopedResearchPacket(f.ctx, tx, f.owner.SessionID, time.Now())
		if err != nil {
			return err
		}
		if len(packet.ConnectorSources) != 0 {
			t.Fatal("scoped research received protected evidence")
		}
		for _, h := range packet.History {
			if h.Key == f.proposal.Opportunities[0].Key {
				t.Fatal("scoped research received unpublished private opportunity")
			}
		}
		for _, h := range packet.IdeaHistory {
			if h.Key == f.proposal.Ideas[0].Key {
				t.Fatal("scoped research received private idea history")
			}
		}
		for _, i := range packet.Ideas {
			if i.ID == ideasstore.PersonalizedIdeaID(f.owner.SessionID, f.proposal.Ideas[0].Key) {
				t.Fatal("scoped research received private current idea")
			}
		}
		wire, err := json.Marshal(packet)
		if err != nil {
			return err
		}
		if strings.Contains(string(wire), "private-fixture-fact") || strings.Contains(string(wire), "private-fixture-draft") {
			t.Fatal("scoped packet leaked private content")
		}
		return nil
	}))
}

func (f *connectorPipelineFixture) assertRevokedIdea(t *testing.T) {
	t.Helper()
	id := ideasstore.PersonalizedIdeaID(f.owner.SessionID, f.proposal.Ideas[0].Key)
	catalog, err := f.s.IdeaCatalog(f.ctx)
	sqltest.Require(t, err)
	for _, item := range catalog {
		if item.ID == id {
			t.Fatal("revoked idea remains in catalog")
		}
	}
	if _, err = f.s.IdeaDetail(f.ctx, id); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("revoked idea detail: %v", err)
	}
	if _, err = f.s.ExecuteIdea(f.ctx, id, ideasdata.ExecuteInput{SessionID: f.owner.SessionID, RequestID: recorderr.NewID(), Mode: ideasdata.Full}); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("revoked idea activation: %v", err)
	}
}

func TestConnectorResearchPipelineDeliveryAndReplay(t *testing.T) {
	f := newConnectorPipelineFixture(t, false)
	f.finish(t)
	f.assertSavedSources(t)
	f.assertResearchIsolation(t)
	calls := f.calls.Load()
	sqltest.Require(t, f.s.Tick(f.ctx, time.Now()))
	if f.calls.Load() != calls {
		t.Fatal("ordinary Tick performed connector authorization I/O")
	}
	if f.messages(t) != 0 {
		t.Fatal("ordinary Tick delivered private opportunity")
	}
	var pending string
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT status FROM proactivity_opportunities`).Scan(&pending))
	if pending != "pending" {
		t.Fatalf("ordinary Tick lost private pending message: %s", pending)
	}
	sqltest.Require(t, f.s.DispatchProactiveDelivery(f.ctx, time.Now()))
	sqltest.Require(t, f.s.DispatchProactiveDelivery(f.ctx, time.Now()))
	if f.messages(t) != 1 {
		t.Fatal("dedicated dispatcher did not deliver exactly once")
	}
	if f.calls.Load() <= calls {
		t.Fatal("dispatcher skipped live authorization")
	}
	id := ideasstore.PersonalizedIdeaID(f.owner.SessionID, f.proposal.Ideas[0].Key)
	catalog, err := f.s.IdeaCatalog(f.ctx)
	sqltest.Require(t, err)
	found := false
	for _, item := range catalog {
		found = found || item.ID == id
	}
	if !found {
		t.Fatal("authorized idea missing")
	}
	_, err = f.s.IdeaDetail(f.ctx, id)
	sqltest.Require(t, err)
	side, err := f.s.CreateSession(f.ctx, chatdata.SessionInput{Title: "Activation receipt", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	input := ideasdata.ExecuteInput{SessionID: side.ID, RequestID: recorderr.NewID(), Mode: ideasdata.Full}
	execution, err := f.s.ExecuteIdea(f.ctx, id, input)
	sqltest.Require(t, err)
	if execution.Status != ideasdata.Completed || execution.App.ID == "" {
		t.Fatal("idea activation did not complete")
	}
	f.allowed.Store(false)
	f.assertRevokedIdea(t)
	calls = f.calls.Load()
	replay, err := f.s.ExecuteIdea(f.ctx, id, input)
	sqltest.Require(t, err)
	if replay.ID != execution.ID || replay.App.ID != execution.App.ID {
		t.Fatal("completed request receipt changed after revocation")
	}
	if f.calls.Load() != calls {
		t.Fatal("receipt replay unnecessarily reauthorized content")
	}
	var count int
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM idea_executions`).Scan(&count))
	if count != 1 {
		t.Fatal("replay or revoked activation created another execution")
	}
}

func TestConnectorResearchPipelineRevocation(t *testing.T) {
	for _, stage := range []string{"finish", "delivery", "omitted_citations"} {
		t.Run(stage, func(t *testing.T) {
			f := newConnectorPipelineFixture(t, stage == "omitted_citations")
			if stage == "finish" {
				f.work = claimDaily(t, f.s, f.work)
				f.allowed.Store(false)
				if err := f.s.ValidateProactiveSources(f.ctx, f.work, f.packet); !errors.Is(err, connectorcontract.ErrPermissionDenied) {
					t.Fatalf("revoked checkpoint accepted: %v", err)
				}
				if err := f.s.FinishIdeas(f.ctx, f.work, f.packet, f.proposal, f.selection); !errors.Is(err, connectorcontract.ErrPermissionDenied) {
					t.Fatalf("revoked completion accepted: %v", err)
				}
				var count int
				sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT (SELECT count(*) FROM proactivity_opportunities)+(SELECT count(*) FROM ideas)+(SELECT count(*) FROM deliveries)`).Scan(&count))
				if count != 0 {
					t.Fatal("revoked completion leaked outputs")
				}
				return
			}
			f.finish(t)
			f.assertSavedSources(t)
			f.assertResearchIsolation(t)
			f.allowed.Store(false)
			calls := f.calls.Load()
			sqltest.Require(t, f.s.Tick(f.ctx, time.Now()))
			if f.calls.Load() != calls {
				t.Fatal("ordinary Tick contacted connector")
			}
			if f.messages(t) != 0 {
				t.Fatal("ordinary Tick bypassed revocation")
			}
			if err := f.s.DispatchProactiveDelivery(f.ctx, time.Now()); err != nil && !errors.Is(err, connectorcontract.ErrPermissionDenied) {
				t.Fatal(err)
			}
			sqltest.Require(t, f.s.DispatchProactiveDelivery(f.ctx, time.Now()))
			if f.messages(t) != 0 {
				t.Fatal("revoked private draft delivered")
			}
			var opportunity, outbox string
			sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT p.status,d.status FROM proactivity_opportunities p JOIN deliveries d USING(delivery_id)`).Scan(&opportunity, &outbox))
			if opportunity != "stale" || outbox != "expired" {
				t.Fatalf("revocation did not invalidate pending delivery: %s/%s", opportunity, outbox)
			}
			f.assertRevokedIdea(t)
		})
	}
}

func TestConnectorResearchPipelineContentObservationIdentity(t *testing.T) {
	f := newConnectorPipelineFixture(t, false)
	sqltest.Require(t, f.s.FinishProactivity(f.ctx, f.work, f.packet, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "Keep quiet without an actionable finding."}))
	// Advance only the existing cadence eligibility; elapsed time itself must not create a fact.
	ageCheck := func() {
		t.Helper()
		_, err := f.s.Pool.ExecContext(f.ctx, `UPDATE proactivity_checks SET checked_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-241 minutes') || '000000+00:00') WHERE session_id=?1`, f.owner.SessionID)
		sqltest.Require(t, err)
	}
	countWorks := func() int {
		t.Helper()
		var n int
		sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&n))
		return n
	}
	ageCheck()
	f.page.Cursor = "two"
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "one", f.page, f.owner))
	sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
	if countWorks() != 1 {
		t.Fatal("same-content verification refresh triggered a new observation")
	}
	f.page.Cursor = "three"
	f.page.Observations[0].Evidence = json.RawMessage(`{"text":"private-fixture-fact: the calendar now has three options"}`)
	sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "two", f.page, f.owner))
	sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
	if countWorks() != 2 {
		t.Fatal("new protected content failed to trigger a new observation")
	}
	work, err := f.s.Claim(f.ctx, "fixture", time.Minute)
	sqltest.Require(t, err)
	next, err := f.s.ProactivePacket(f.ctx, work)
	sqltest.Require(t, err)
	if next.Signature == f.packet.Signature || len(next.ConnectorSources) != 1 || next.ConnectorSources[0].ID == f.packet.ConnectorSources[0].ID || !strings.Contains(string(next.ConnectorSources[0].Excerpt), "three options") {
		t.Fatal("new observation did not bind the new protected version")
	}
	// The completed work is rejected at the lease boundary, before upstream
	// authorization. This is distinct from checking a stale source on live work.
	calls := f.calls.Load()
	if err := f.s.ValidateProactiveSources(f.ctx, f.work, f.packet); !errors.Is(err, job.ErrLease) {
		t.Fatalf("completed work did not lose its lease: %v", err)
	}
	if f.calls.Load() != calls {
		t.Fatal("completed work reached upstream authorization")
	}
	stale := next
	stale.ConnectorSources = f.packet.ConnectorSources
	if err := f.s.ValidateProactiveSources(f.ctx, work, stale); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("live work did not reject the superseded source binding: %v", err)
	}
	if f.calls.Load() != calls {
		t.Fatal("superseded local source reached upstream authorization")
	}
	sqltest.Require(t, f.s.ValidateProactiveSources(f.ctx, work, next))
	if f.calls.Load() <= calls {
		t.Fatal("current source skipped upstream authorization")
	}
}
