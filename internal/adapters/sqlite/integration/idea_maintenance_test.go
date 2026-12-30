package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type maintenanceFixture struct {
	s            *sqlite.Store
	ctx          context.Context
	sid, message string
	goal, other  goalsdata.Goal
	ids          []string
}

func newMaintenanceFixture(t *testing.T, count int) maintenanceFixture {
	t.Helper()
	s, ctx := sqltest.Database(t)
	setObservationMorning(t, s)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	msg := proactiveMessage(t, s, session.ID, "Compare price and features. Keep both parts.", time.Now().Add(-time.Hour))
	goal, err := s.CreateTrackingGoal(ctx, session.ID, goalsdata.Creation{Body: "Compare price and features."}, "comparison")
	sqltest.Require(t, err)
	other, err := s.CreateGoal(ctx, session.ID, goalsdata.Creation{Body: "An unrelated archive filing task."})
	sqltest.Require(t, err)
	f := maintenanceFixture{s, ctx, session.ID, msg, goal, other, nil}
	// Each real publication respects the ordinary proposal limit of three.
	for first := 0; first < count; first += 3 {
		if first > 0 {
			proactiveMessage(t, s, session.ID, fmt.Sprintf("Publish the next independent comparison %d.", first), time.Now())
		}
		sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(time.Duration(first/3)*24*time.Hour)))
		w, err := s.Claim(ctx, "maintenance-fixture", time.Minute)
		sqltest.Require(t, err)
		w = claimDaily(t, s, w)
		p, err := s.ProactivePacket(ctx, w)
		sqltest.Require(t, err)
		proposal := proactivitydata.Proposal{}
		selection := proactivitydata.Selection{Reason: "Fixture authored original promises"}
		for i := first; i < min(first+3, count); i++ {
			key := fmt.Sprintf("comparison-%d", i)
			idea := reviewedLegacyIdea(t, ideasdata.Proposal{Key: key, Detail: ideasdata.Detail{Summary: ideasdata.Summary{Category: "生活规划", Title: "Compare plans", Summary: "Price and features", Kind: chatdata.SessionApp}, Preview: ideasdata.Preview{Title: "Comparison", Description: "Original two parts"}, Items: []ideasdata.Item{{ID: "price", Title: "Price", Summary: "Annual cost", Selectable: true}, {ID: "features", Title: "Features", Summary: "Offline export", Selectable: true}}}, Sections: map[string]string{"price": "A costs 468, B costs 708.", "features": "A supports offline export."}, EvidenceMessageIDs: []string{msg}})
			proposal.Ideas = append(proposal.Ideas, idea)
			selection.IdeaKeys = append(selection.IdeaKeys, key)
			f.ids = append(f.ids, ideasstore.PersonalizedIdeaID(session.ID, key))
		}
		sqltest.Require(t, s.FinishIdeas(ctx, w, p, proposal, selection))
	}
	return f
}

func (f *maintenanceFixture) packet(t *testing.T) (workdata.Work, proactivitydata.Packet) {
	t.Helper()
	var last *time.Time
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, "SELECT max(checked_at) FROM proactivity_checks").Scan(common.NullableTimeInto(&last)))
	at := time.Now()
	if last != nil {
		at = last.Add(24 * time.Hour)
	}
	sqltest.Require(t, f.s.TickProactivityAt(f.ctx, []string{"fixture"}, at))
	w, err := f.s.Claim(f.ctx, "maintenance-current", time.Minute)
	sqltest.Require(t, err)
	w = claimDaily(t, f.s, w)
	p, err := f.s.ProactivePacket(f.ctx, w)
	sqltest.Require(t, err)
	return w, p
}

func retainMaintenance(t *testing.T, f maintenanceFixture, w workdata.Work, p proactivitydata.Packet, candidates []proactivitydata.IdeaMaintenanceCandidate) {
	t.Helper()
	results := []proactivitydata.IdeaMaintenanceResult{}
	for _, c := range candidates {
		d := proactivitydata.IdeaMaintenanceDecision{IdeaID: c.IdeaID, ContractDigest: c.ContractDigest, Retain: true, Reason: "Original independent promise is not cancelled", EvidenceGoalIDs: []string{c.ChangedGoals[0].ID}}
		for _, item := range c.Detail.Items {
			d.Items = append(d.Items, proactivitydata.IdeaMaintenanceItem{ID: item.ID, State: "unknown", Reason: "No evidence that this original item is completed or cancelled"})
		}
		results = append(results, proactivitydata.IdeaMaintenanceResult{Decision: d, Review: proactivitydata.IdeaMaintenanceReview{IdeaID: c.IdeaID, Approve: true, Reason: "Original contract remains applicable; unrelated goal progress is not cancellation"}})
	}
	// FilterOutputs normalizes empty selected arrays; freeze that exact shape.
	proposal := proactivitydata.Proposal{}
	selection := proactivitydata.Selection{Reason: "Reviewed retention"}
	sqltest.Require(t, proposal.FilterOutputs(selection))
	p.IdeaMaintenance = &proactivitydata.IdeaMaintenanceBatch{Version: 2, Candidates: candidates, Results: results, Retirements: proposal.RetireIdeas}
	sqltest.Require(t, f.s.FinishIdeas(f.ctx, w, p, proposal, selection))
}

func TestIdeaMaintenanceUnrelatedGoalAndAllCandidates(t *testing.T) {
	f := newMaintenanceFixture(t, 4)
	for _, status := range []string{goalsdata.Completed, goalsdata.Archived} {
		g, err := f.s.Goal(f.ctx, f.sid, f.other.ID)
		sqltest.Require(t, err)
		_, err = f.s.UpdateGoal(f.ctx, f.sid, g.ID, goalsdata.Change{Revision: g.Revision, Status: &status})
		sqltest.Require(t, err)
		f.other.Revision++
		w, p := f.packet(t)
		pending := 0
		for _, h := range p.IdeaHistory {
			if h.UnavailableReason == "needs_revalidation" && h.Summary.Title != "" {
				pending++
			}
		}
		if pending != 4 {
			t.Fatalf("original commitments lost during normal unrelated goal evolution: %d", pending)
		}
		candidates, err := loadCurrentMaintenance(t, f.s, f.ctx, w, p, nil)
		sqltest.Require(t, err)
		if len(candidates) != 4 {
			t.Fatalf("remaining cards stranded after batch three: %d", len(candidates))
		}
		retainMaintenance(t, f, w, p, candidates)
		for _, id := range f.ids {
			_, err := f.s.IdeaDetail(f.ctx, id)
			sqltest.Require(t, err)
		}
	}
	var count int
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM idea_reconciliations`).Scan(&count))
	if count != 8 {
		t.Fatalf("receipts=%d", count)
	}
}

func TestIdeaMaintenanceSourceProtections(t *testing.T) {
	for _, kind := range []string{"body", "title", "category", "raw_revision", "deleted_message", "edited_message", "missing_transition", "retired", "lease", "scope"} {
		t.Run(kind, func(t *testing.T) {
			f := newMaintenanceFixture(t, 1)
			g, err := f.s.Goal(f.ctx, f.sid, f.goal.ID)
			sqltest.Require(t, err)
			summary := "Price checked; features remain."
			change := goalsdata.Change{Revision: g.Revision, Metadata: goalsdata.Metadata{Summary: &summary}}
			switch kind {
			case "body":
				body := "Different goal"
				change.Body = &body
			case "title":
				title := "Different commitment"
				change.Title = &title
			case "category":
				category := workdata.GoalCategory("career")
				change.Category = &category
			}
			_, err = f.s.UpdateGoal(f.ctx, f.sid, g.ID, change)
			sqltest.Require(t, err)
			switch kind {
			case "raw_revision":
				_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE goals SET revision=revision+1 WHERE session_id=?1 AND goal_id=?2`, f.sid, g.ID)
			case "deleted_message":
				_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE messages SET deleted_at=utc_now() WHERE message_id=?1 AND EXISTS(SELECT 1 FROM session_events s WHERE s.session_id=?2 AND s.event_seq=messages.event_seq)`, f.message, f.sid)
			case "edited_message":
				_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE messages SET body=body||' changed' WHERE message_id=?1`, f.message)
			case "missing_transition":
				_, err = f.s.Pool.ExecContext(f.ctx, `DELETE FROM goal_transitions WHERE session_id=?1`, f.sid)
			case "retired":
				_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE ideas SET is_active=false,retired_at=(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00') WHERE idea_id=?1`, f.ids[0])
			}
			sqltest.Require(t, err)
			if kind == "deleted_message" || kind == "missing_transition" {
				proactiveMessage(t, f.s, f.sid, "Unrelated new fact after deletion.", time.Now())
			}
			w, p := f.packet(t)
			if kind == "lease" {
				w.Owner = "wrong"
			}
			if kind == "scope" {
				p.SessionID = "other"
			}
			candidates, err := loadCurrentMaintenance(t, f.s, f.ctx, w, p, nil)
			if kind == "lease" {
				if !errors.Is(err, job.ErrLease) {
					t.Fatalf("lease=%v", err)
				}
				return
			}
			if kind == "scope" {
				if !errors.Is(err, recorderr.ErrInvalid) {
					t.Fatalf("scope=%v", err)
				}
				return
			}
			sqltest.Require(t, err)
			if len(candidates) != 0 {
				t.Fatalf("invalid original source was eligible: %s", kind)
			}
		})
	}
}

func TestIdeaMaintenanceImmutableReceiptsAndFinalBoundary(t *testing.T) {
	f := newMaintenanceFixture(t, 1)
	summary := "Price checked; features remain."
	_, err := f.s.UpdateGoal(f.ctx, f.sid, f.goal.ID, goalsdata.Change{Revision: f.goal.Revision, Metadata: goalsdata.Metadata{Summary: &summary}})
	sqltest.Require(t, err)
	w, p := f.packet(t)
	candidates, err := loadCurrentMaintenance(t, f.s, f.ctx, w, p, nil)
	sqltest.Require(t, err)
	if len(candidates) != 1 {
		t.Fatal(len(candidates))
	}
	if _, err = f.s.Pool.ExecContext(f.ctx, `UPDATE goal_transitions SET origin='goal_bookkeeping' WHERE session_id=?1`, f.sid); err == nil {
		t.Fatal("transition mutable")
	}
	stale := candidates
	_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE messages SET body=body||' late change' WHERE message_id=?1`, f.message)
	sqltest.Require(t, err)
	if err = validateCurrentMaintenance(f.s, f.ctx, w, p, stale, nil); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("late source rewrite=%v", err)
	}
	sqltest.Require(t, f.s.Write(f.ctx, func(tx *common.Tx) error {
		var n int
		err := tx.QueryRowContext(f.ctx, `SELECT count(*) FROM idea_reconciliations`).Scan(&n)
		if n != 0 {
			t.Fatal("proof committed before final source check")
		}
		return err
	}))
}

func TestIdeaMaintenanceNegativeReviewRetiresDurably(t *testing.T) {
	f := newMaintenanceFixture(t, 1)
	input := ideasdata.ExecuteInput{SessionID: f.sid, RequestID: recorderr.NewID(), Mode: ideasdata.SelectedItems, ItemIDs: []string{"price"}}
	old, err := f.s.ExecuteIdea(f.ctx, f.ids[0], input)
	sqltest.Require(t, err)
	summary := "User cancelled the entire comparison."
	rejection := "Cancel the entire comparison; I no longer want either price or feature work."
	rejectionID := proactiveMessage(t, f.s, f.sid, rejection, time.Now())
	_, err = f.s.UpdateGoal(f.ctx, f.sid, f.goal.ID, goalsdata.Change{Revision: f.goal.Revision, Metadata: goalsdata.Metadata{Summary: &summary}})
	sqltest.Require(t, err)
	w, p := f.packet(t)
	candidates, err := loadCurrentMaintenance(t, f.s, f.ctx, w, p, nil)
	sqltest.Require(t, err)
	if len(candidates) != 1 {
		t.Fatal(len(candidates))
	}
	c := candidates[0]
	d := proactivitydata.IdeaMaintenanceDecision{IdeaID: c.IdeaID, ContractDigest: c.ContractDigest, Retain: false, EvidenceGoalIDs: []string{f.goal.ID}, Evidence: []proactivitydata.Citation{{MessageID: rejectionID, Quote: rejection}}, Reason: "Whole original comparison cancelled by current explicit user message"}
	for _, item := range c.Detail.Items {
		d.Items = append(d.Items, proactivitydata.IdeaMaintenanceItem{ID: item.ID, State: "unknown", Reason: "Cancellation is not a claim of completion"})
	}
	noQuote := d
	noQuote.Evidence = nil
	if c.ValidateDecision(p, noQuote) {
		t.Fatal("changed goal alone authorized permanent retirement")
	}
	proposal := proactivitydata.Proposal{}
	selection := proactivitydata.Selection{Reason: "Independent whole-promise cancellation review"}
	sqltest.Require(t, proposal.FilterOutputs(selection))
	p.IdeaMaintenance = &proactivitydata.IdeaMaintenanceBatch{Version: 2, Candidates: candidates, Retirements: proposal.RetireIdeas, Results: []proactivitydata.IdeaMaintenanceResult{{Decision: d, Review: proactivitydata.IdeaMaintenanceReview{IdeaID: c.IdeaID, Approve: true, Reason: "Current goal explicitly cancels the entire original promise"}}}}
	sqltest.Require(t, f.s.FinishIdeas(f.ctx, w, p, proposal, selection))
	if _, err = f.s.IdeaDetail(f.ctx, c.IdeaID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("retired card=%v", err)
	}
	replay, err := f.s.ExecuteIdea(f.ctx, c.IdeaID, input)
	sqltest.Require(t, err)
	if replay.ID != old.ID {
		t.Fatal("negative maintenance destroyed old receipt")
	}
	var active, retained bool
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT i.is_active,(r.decision_json->>'retain') FROM ideas i JOIN idea_reconciliations r USING(idea_id) WHERE i.idea_id=?1`, c.IdeaID).Scan(&active, &retained))
	if active || retained {
		t.Fatal("negative evidence not durable")
	}
	if _, err = f.s.Pool.ExecContext(f.ctx, `UPDATE idea_reconciliations SET decision_json='{}' WHERE idea_id=?1`, c.IdeaID); err == nil {
		t.Fatal("reconciliation receipt mutable")
	}
}

func TestIdeaMaintenanceTypedBuildersAndRestore(t *testing.T) {
	f := newMaintenanceFixture(t, 1)
	proactiveMessage(t, f.s, f.sid, "Prepare my existing local static and dynamic tool promises.", time.Now())
	w, p := f.packet(t)
	proposal := proactivitydata.Proposal{}
	selection := proactivitydata.Selection{Reason: "Original reviewed typed promises"}
	for _, kind := range []string{ideas.StaticBuild, ideas.DynamicBuild} {
		card := sqltest.TypedIdeaFixture(t, kind)
		card.EvidenceMessageIDs = []string{f.message}
		contract, err := ideas.CompileReview(f.ctx, card)
		sqltest.Require(t, err)
		assessment := ideasdata.Assessment{Key: contract.Key, Digest: contract.Digest, Feasibility: 4, Personalization: 4, Novelty: 4, Value: 4, Craft: 4, Reason: "Controlled actual selected typed output review"}
		for _, item := range contract.Items {
			quote := []rune(item.Content)
			if len(quote) > 120 {
				quote = quote[:120]
			}
			assessment.Bindings = append(assessment.Bindings, ideasdata.ReviewBinding{ItemID: item.ItemID, TargetDigest: item.Digest, Fulfilled: true, Quote: string(quote)})
		}
		sqltest.Require(t, contract.Validate(assessment))
		card.Review = &assessment
		proposal.Ideas = append(proposal.Ideas, card)
		selection.IdeaKeys = append(selection.IdeaKeys, card.Key)
	}
	sqltest.Require(t, f.s.FinishIdeas(f.ctx, w, p, proposal, selection))
	summary := "Some unrelated bookkeeping evolved; original typed promises remain unknown, not completed."
	_, err := f.s.UpdateGoal(f.ctx, f.sid, f.goal.ID, goalsdata.Change{Revision: f.goal.Revision, Metadata: goalsdata.Metadata{Summary: &summary}})
	sqltest.Require(t, err)
	f.other.Revision++
	w, p = f.packet(t)
	candidates, err := loadCurrentMaintenance(t, f.s, f.ctx, w, p, nil)
	sqltest.Require(t, err)
	if len(candidates) != 3 {
		t.Fatalf("typed candidates=%d", len(candidates))
	}
	// Persist the private candidate evidence using the real work checkpoint, then
	// recover exactly those bytes before final apply; no model reconstruction.
	raw, err := json.Marshal(map[string]any{"version": 3, "maintenanceCandidates": candidates})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(f.s, f.ctx, w, raw))
	var saved json.RawMessage
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT payload_json FROM work_records WHERE work_id=?1 AND domain='ideas'`, w.ID).Scan(common.JsonInto(&saved)))
	var checkpoint struct {
		Candidates []proactivitydata.IdeaMaintenanceCandidate `json:"maintenanceCandidates"`
	}
	sqltest.Require(t, json.Unmarshal(saved, &checkpoint))
	restored := checkpoint.Candidates
	sqltest.Require(t, validateCurrentMaintenance(f.s, f.ctx, w, p, restored, nil))
	retainMaintenance(t, f, w, p, restored)
	for _, kind := range []string{ideas.StaticBuild, ideas.DynamicBuild} {
		t.Run(kind, func(t *testing.T) {
			id := ideasstore.PersonalizedIdeaID(f.sid, kind)
			item := "compare"
			if kind == ideas.StaticBuild {
				item = "checklist"
			}
			input := ideasdata.ExecuteInput{SessionID: f.sid, RequestID: recorderr.NewID(), Mode: ideasdata.SelectedItems, ItemIDs: []string{item}}
			result, err := f.s.ExecuteIdea(f.ctx, id, input)
			sqltest.Require(t, err)
			result = sqltest.CompleteIdeaBuild(t, f.s, f.ctx, result)
			if result.Status != ideasdata.Completed {
				t.Fatal(result.Status)
			}
			replay, err := f.s.ExecuteIdea(f.ctx, id, input)
			sqltest.Require(t, err)
			if replay.ID != result.ID {
				t.Fatal("typed receipt changed")
			}
			switch kind {
			case ideas.StaticBuild:
				page, err := f.s.StaticPage(f.ctx, result.App.ID, "")
				sqltest.Require(t, err)
				body := string(page.Files["index.html"])
				if !strings.Contains(body, "选择的卡片") || strings.Contains(body, "未选中的卡片") {
					t.Fatal("static selected range changed")
				}
			case ideas.DynamicBuild:
				pub, err := f.s.DynamicPublication(f.ctx, result.App.ID)
				sqltest.Require(t, err)
				_, created, err := f.s.ActOnDynamicApp(f.ctx, result.App.ID, pub.Version, dynamicdata.Call{Name: "add_item", ID: "maintenance-action", Args: json.RawMessage(`{"title":"Actual maintained state"}`)})
				sqltest.Require(t, err)
				if !created {
					t.Fatal("dynamic action not applied")
				}
				data, err := f.s.QueryDynamicApp(f.ctx, result.App.ID, pub.Version, dynamicdata.Call{Name: "list_items"})
				sqltest.Require(t, err)
				encoded, err := json.Marshal(data)
				sqltest.Require(t, err)
				if !strings.Contains(string(encoded), "Actual maintained state") {
					t.Fatal("dynamic state was not read back")
				}
			}
		})
	}
}

func loadCurrentMaintenance(t *testing.T, s *sqlite.Store, ctx context.Context, w workdata.Work, p proactivitydata.Packet, r []proactivitydata.IdeaRetirement) ([]proactivitydata.IdeaMaintenanceCandidate, error) {
	t.Helper()
	a, err := s.LoadIdeaMaintenanceV2(ctx, w, p, r)
	if err == nil && len(a.Exclusions) != 0 {
		t.Fatalf("unexpected current fixture exclusions: %+v", a.Exclusions)
	}
	return a.Candidates, err
}

func validateCurrentMaintenance(s *sqlite.Store, ctx context.Context, w workdata.Work, p proactivitydata.Packet, c []proactivitydata.IdeaMaintenanceCandidate, r []proactivitydata.IdeaRetirement) error {
	_, err := s.CheckIdeaMaintenanceV2(ctx, w, p, c, nil, r, "restore")
	return err
}
