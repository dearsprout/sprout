package integration_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func localResearchFixture(t *testing.T) (*sqlite.Store, context.Context, workdata.Work, proactivitydata.Packet, string, goalsdata.Goal) {
	t.Helper()
	s, ctx := sqltest.Database(t)
	setObservationMorning(t, s)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	old := proactiveMessage(t, s, primary.ID, "Atlas 50% project: I finished chapter one; compare the two remaining plans.", time.Now().Add(-30*24*time.Hour))
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		for i := 0; i < 65; i++ {
			if err := transaction.AppendEventAt(ctx, tx, primary.ID, "", "message.created", "Recent unrelated conversation", "user", nil, recorderr.NewID(), time.Now().Add(-20*time.Minute)); err != nil {
				return err
			}
		}
		return nil
	}))
	g, err := s.CreateGoal(ctx, primary.ID, goalsdata.Creation{Body: "Atlas project. " + strings.Repeat("x", 9000) + " original goal tail"})
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `INSERT INTO goal_entries(session_id,goal_id,entry_id,body) VALUES(?1,?2,'old-progress',?3)`, primary.ID, g.ID, "Atlas chapter one completed. "+strings.Repeat("p", 9000)+" original progress tail")
	sqltest.Require(t, err)
	sqltest.Require(t, s.TickProactivity(ctx, []string{"fixture"}))
	w, err := s.Claim(ctx, "local-fixture", time.Minute)
	sqltest.Require(t, err)
	p, err := s.ProactivePacket(ctx, w)
	sqltest.Require(t, err)
	return s, ctx, w, p, old, g
}

func addLocalSearch(t *testing.T, s *sqlite.Store, ctx context.Context, w workdata.Work, p *proactivitydata.Packet, q proactivitydata.LocalQuery) proactivitydata.LocalSearch {
	t.Helper()
	result, err := s.SearchProactiveLocal(ctx, w, *p, q)
	sqltest.Require(t, err)
	if p.LocalResearch == nil {
		p.LocalResearch = &proactivitydata.LocalResearch{Version: 1}
	}
	p.LocalResearch.Searches = append(p.LocalResearch.Searches, result)
	return result
}

func localOffer(p proactivitydata.Packet, id string) proactivitydata.Proposal {
	return proactivitydata.Proposal{Opportunities: []proactivitydata.Opportunity{{Key: "atlas:compare", Kind: "offer", Text: "The remaining Atlas comparison is ready.", Reason: "The requested remaining work", Evidence: []proactivitydata.Citation{{MessageID: id, Quote: "compare the two remaining plans."}}, ExpiresAt: p.ObservedAt.Add(time.Hour)}}}
}

func TestLocalResearchDirectedOldEvidenceAndBounds(t *testing.T) {
	s, ctx, w, p, old, g := localResearchFixture(t)
	signature := p.Signature
	for _, m := range p.Messages {
		if m.ID == old {
			t.Fatal("old source unexpectedly inside recent 60")
		}
	}
	result := addLocalSearch(t, s, ctx, w, &p, proactivitydata.LocalQuery{Kind: "messages", Text: "50%"})
	if len(result.Sources) != 1 || result.Sources[0].Message.ID != old {
		t.Fatalf("literal search %+v", result)
	}
	if _, err := s.SearchProactiveLocal(ctx, w, p, proactivitydata.LocalQuery{Kind: "messages", Text: " 50% "}); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("repeat %v", err)
	}
	result = addLocalSearch(t, s, ctx, w, &p, proactivitydata.LocalQuery{Kind: "goals", GoalID: g.ID})
	if len(result.Sources) != 1 || len(result.Sources[0].Goal.Body) != 8192 {
		t.Fatalf("goal detail %+v", result)
	}
	result = addLocalSearch(t, s, ctx, w, &p, proactivitydata.LocalQuery{Kind: "progress", GoalID: g.ID, Text: "chapter"})
	if len(result.Sources) != 1 || result.Sources[0].ID != "progress:"+g.ID+":old-progress" {
		t.Fatalf("progress detail %+v", result)
	}
	if _, err := s.SearchProactiveLocal(ctx, w, p, proactivitydata.LocalQuery{Kind: "messages", Text: "unrelated"}); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("fourth query %v", err)
	}
	sqltest.Require(t, p.Validate(localOffer(p, old)))
	projected := proactivity.ModelPacket(p)
	if projected.LocalResearch != nil || len(projected.Messages) != 61 || len(p.Messages) != 60 || p.Signature != signature {
		t.Fatal("projection mutated original or leaked host record")
	}
	sqltest.Require(t, s.ValidateProactiveSources(ctx, w, p))
}

func TestLocalResearchHiddenDeletedCrossSessionAndEmpty(t *testing.T) {
	s, ctx, w, p, _, _ := localResearchFixture(t)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "Other"})
	sqltest.Require(t, err)
	proactiveMessage(t, s, other.ID, "Only elsewhere classifiedneedle", time.Now())
	hidden := proactiveMessage(t, s, w.SessionID, "Hidden classifiedneedle", time.Now())
	_, err = s.Pool.ExecContext(ctx, `UPDATE chat_events SET visibility='hidden' WHERE message_id=?1`, hidden)
	sqltest.Require(t, err)
	deleted := proactiveMessage(t, s, w.SessionID, "Deleted classifiedneedle", time.Now())
	_, err = s.Pool.ExecContext(ctx, `UPDATE messages SET deleted_at=utc_now() WHERE message_id=?1 AND EXISTS(SELECT 1 FROM session_events s WHERE s.session_id=?2 AND s.event_seq=messages.event_seq)`, deleted, w.SessionID)
	sqltest.Require(t, err)
	// These two excluded rows do not change the visible recent signature.
	result := addLocalSearch(t, s, ctx, w, &p, proactivitydata.LocalQuery{Kind: "messages", Text: "classifiedneedle"})
	if len(result.Sources) != 0 {
		t.Fatalf("excluded content leaked %+v", result)
	}
	if _, err := s.SearchProactiveLocal(ctx, w, p, result.Query); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal("empty repeat not stopped", err)
	}
	result = addLocalSearch(t, s, ctx, w, &p, proactivitydata.LocalQuery{Kind: "messages", Text: "Recent"})
	if len(result.Sources) != 8 {
		t.Fatalf("result limit %d", len(result.Sources))
	}
	copied := p
	copied.LocalResearch = &proactivitydata.LocalResearch{Version: 1, Searches: []proactivitydata.LocalSearch{result}}
	copied.LocalResearch.Searches[0].Sources[0].SessionID = other.ID
	if err := s.ValidateProactiveSources(ctx, w, copied); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("foreign source accepted: %v", err)
	}
}

func TestLocalResearchFullValuesInvalidateBeforeApply(t *testing.T) {
	for _, kind := range []string{"old_message", "recent_message", "goal", "progress", "hidden", "deleted"} {
		t.Run(kind, func(t *testing.T) {
			s, ctx, w, p, old, g := localResearchFixture(t)
			addLocalSearch(t, s, ctx, w, &p, proactivitydata.LocalQuery{Kind: "messages", Text: "Atlas"})
			var err error
			switch kind {
			case "old_message":
				_, err = s.Pool.ExecContext(ctx, `UPDATE messages SET body=body || ' changed tail' WHERE message_id=?1`, old)
			case "recent_message":
				// Refresh a snapshot containing a long message, then alter only its tail.
				_, err = s.Pool.ExecContext(ctx, `UPDATE messages SET body=?2 WHERE message_id=?1`, p.Messages[0].ID, strings.Repeat("a", 9000)+"old tail")
				sqltest.Require(t, err)
				sqltest.Require(t, s.Finish(ctx, w, "", proactivitydata.EvidenceChanged))
				w, p = observationAt(t, s, p.ObservedAt.Add(4*time.Hour), true)
				addLocalSearch(t, s, ctx, w, &p, proactivitydata.LocalQuery{Kind: "messages", Text: "Atlas"})
				sqltest.Require(t, s.ValidateProactiveSources(ctx, w, p))
				_, err = s.Pool.ExecContext(ctx, `UPDATE messages SET body=?2 WHERE message_id=?1`, p.Messages[0].ID, strings.Repeat("a", 9000)+"new tail")
			case "goal":
				_, err = s.Pool.ExecContext(ctx, `UPDATE goals SET body=body || ' changed tail' WHERE session_id=?1 AND goal_id=?2`, w.SessionID, g.ID)
			case "progress":
				_, err = s.Pool.ExecContext(ctx, `UPDATE goal_entries SET body=body || ' changed tail' WHERE session_id=?1 AND entry_id='old-progress'`, w.SessionID)
			case "hidden":
				_, err = s.Pool.ExecContext(ctx, `UPDATE chat_events SET visibility='hidden' WHERE message_id=?1`, old)
			case "deleted":
				_, err = s.Pool.ExecContext(ctx, `UPDATE messages SET deleted_at=utc_now() WHERE message_id=?1 AND EXISTS(SELECT 1 FROM session_events s WHERE s.session_id=?2 AND s.event_seq=messages.event_seq)`, old, w.SessionID)
			}
			sqltest.Require(t, err)
			if err := s.ValidateProactiveSources(ctx, w, p); !errors.Is(err, recorderr.ErrConflict) {
				t.Fatalf("changed source not rejected: %v", err)
			}
			sqltest.Require(t, s.FinishProactivity(ctx, w, p, localOffer(p, old), proactivitydata.Selection{Keys: []string{"atlas:compare"}, Reason: "useful"}))
			var count int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM proactivity_opportunities`).Scan(&count))
			if count != 0 {
				t.Fatal("stale result committed")
			}
		})
	}
}

func TestLocalResearchDeliveryActivationAndReadOnlyGoal(t *testing.T) {
	s, ctx, w, p, old, g := localResearchFixture(t)
	addLocalSearch(t, s, ctx, w, &p, proactivitydata.LocalQuery{Kind: "messages", Text: "Atlas"})
	addLocalSearch(t, s, ctx, w, &p, proactivitydata.LocalQuery{Kind: "goals", GoalID: g.ID})
	proposal := localOffer(p, old)
	idea := sqltest.PersonalizedFixture()
	idea.EvidenceMessageIDs = []string{old}
	idea = reviewedLegacyIdea(t, idea)
	proposal.Ideas = []ideasdata.Proposal{idea}
	original := proactivitydata.Digest(p.LocalResearch)
	w = claimDaily(t, s, w)
	sqltest.Require(t, s.FinishIdeas(ctx, w, p, proposal, proactivitydata.Selection{Keys: []string{"atlas:compare"}, IdeaKeys: []string{idea.Key}, Reason: "confirmed remaining work"}))
	if proactivitydata.Digest(p.LocalResearch) != original {
		t.Fatal("changed preparation source record")
	}
	var stored *proactivitydata.LocalResearch
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT local_research_json FROM proactivity_opportunities`).Scan(common.JsonInto(&stored)))
	found := false
	for _, source := range stored.Sources() {
		if source.Goal != nil && source.Goal.ID == g.ID {
			found = true
			if source.Goal.Revision != g.Revision {
				t.Fatal("published source changed", source.Goal.Revision)
			}
		}
	}
	if !found {
		t.Fatal("goal binding absent")
	}
	sqltest.Require(t, s.LocalResearchCurrent(ctx, w.SessionID, stored))
	_, err := s.IdeaDetail(ctx, ideasstore.PersonalizedIdeaID(w.SessionID, idea.Key))
	sqltest.Require(t, err)
	calls := 0
	s.SetProactiveDeliveryReviewer(func(_ context.Context, d proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
		calls++
		present := false
		for _, m := range proactivity.ModelPacket(d.Context).Messages {
			present = present || m.ID == old
		}
		if !present {
			t.Error("final model lost old local evidence")
		}
		return proactivitydata.DeliveryDecision{Send: true, Text: d.Draft}, nil
	})
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
	if calls != 1 {
		t.Fatal("own goal progress invalidated final delivery", calls)
	}
	id := ideasstore.PersonalizedIdeaID(w.SessionID, idea.Key)
	if _, err := s.Pool.ExecContext(ctx, `UPDATE ideas SET local_research_json=NULL WHERE idea_id=?1`, id); err == nil {
		t.Fatal("local derivation is mutable")
	}
	executedInput := ideasdata.ExecuteInput{SessionID: w.SessionID, RequestID: recorderr.NewID(), Mode: ideasdata.Full}
	completed, err := s.ExecuteIdea(ctx, id, executedInput)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE messages SET body=body || ' revised' WHERE message_id=?1`, old)
	sqltest.Require(t, err)
	replay, err := s.ExecuteIdea(ctx, id, executedInput)
	sqltest.Require(t, err)
	if replay.ID != completed.ID {
		t.Fatal("local source change destroyed completed receipt")
	}
	if _, err = s.IdeaDetail(ctx, id); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatal("stale card readable", err)
	}
	if _, err = s.ExecuteIdea(ctx, id, ideasdata.ExecuteInput{SessionID: w.SessionID, RequestID: recorderr.NewID(), Mode: ideasdata.Full}); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatal("stale card activated", err)
	}
}

func TestLocalResearchCheckpointLeaseAndFinalBoundary(t *testing.T) {
	s, ctx, w, p, old, _ := localResearchFixture(t)
	addLocalSearch(t, s, ctx, w, &p, proactivitydata.LocalQuery{Kind: "messages", Text: "Atlas"})
	raw, err := json.Marshal(p)
	sqltest.Require(t, err)
	var restored proactivitydata.Packet
	sqltest.Require(t, json.Unmarshal(raw, &restored))
	sqltest.Require(t, s.ValidateProactiveSources(ctx, w, restored))
	stale := w
	stale.Owner = "different"
	if _, err := s.SearchProactiveLocal(ctx, stale, restored, proactivitydata.LocalQuery{Kind: "messages", Text: "remaining"}); !errors.Is(err, job.ErrLease) {
		t.Fatalf("stale lease %v", err)
	}
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, localOffer(p, old), proactivitydata.Selection{Keys: []string{"atlas:compare"}, Reason: "useful"}))
	s.SetProactiveDeliveryReviewer(func(_ context.Context, d proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
		_, err := s.Pool.ExecContext(ctx, `UPDATE messages SET body=body || ' changed after final read' WHERE message_id=?1`, old)
		sqltest.Require(t, err)
		return proactivitydata.DeliveryDecision{Send: true, Text: d.Draft}, nil
	})
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
	var status string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM proactivity_opportunities`).Scan(&status))
	if status != "stale" {
		t.Fatal("final source edit did not invalidate", status)
	}
}

func TestLocalResearchBatchesSharedSourcesAcrossManyCards(t *testing.T) {
	s, ctx, w, p, _, _ := localResearchFixture(t)
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		for i := 0; i < 60; i++ {
			if err := transaction.AppendEventAt(ctx, tx, w.SessionID, "", "message.created", "Further recent conversation", "user", nil, recorderr.NewID(), time.Now().Add(-5*time.Minute)); err != nil {
				return err
			}
		}
		return nil
	}))
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "quiet"}))
	w, p = observationAt(t, s, p.ObservedAt.Add(4*time.Hour), true)
	addLocalSearch(t, s, ctx, w, &p, proactivitydata.LocalQuery{Kind: "messages", Text: "Atlas"})
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		for i := 0; i < 20; i++ {
			idea := sqltest.PersonalizedFixture()
			idea.Key = fmt.Sprintf("shared-local-%02d", i)
			if err := ideasstore.ApplyProactiveIdeasWithConnectors(ctx, tx, w.SessionID, []ideasdata.Proposal{idea}, time.Now(), p); err != nil {
				return err
			}
		}
		return nil
	}))
	tx, err := s.BeginTx(ctx, nil)
	sqltest.Require(t, err)
	defer tx.Rollback()
	wrapped := tx
	counted := common.TransactionMetadata(tx)
	start := time.Now()
	current, err := transaction.BackgroundPacket(ctx, wrapped, w.SessionID, time.Now(), true)
	sqltest.Require(t, err)
	if len(current.IdeaHistory) != 20 {
		t.Fatal("missing cards", len(current.IdeaHistory))
	}
	for i := 0; i < 20; i++ {
		sqltest.Require(t, transaction.LocalResearchCurrent(ctx, wrapped, w.SessionID, p.LocalResearch))
	}
	if counted.SourceQueries != 3 {
		t.Fatalf("shared source reads must be 3 batches, got %d", counted.SourceQueries)
	}
	t.Logf("126 messages, 20 cards, %d unique sources: %d source SELECTs in %s", len(p.LocalResearch.Sources()), counted.SourceQueries, time.Since(start))
	sqltest.Require(t, tx.Rollback())
	// Ordinary catalog reads must not wait behind the publishing writer lock.
	lockTx, err := s.BeginTx(ctx, nil)
	sqltest.Require(t, err)
	defer lockTx.Rollback()
	check, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	catalog, err := s.IdeaCatalog(check)
	sqltest.Require(t, err)
	if len(catalog) != 21 {
		t.Fatal("catalog count", len(catalog))
	}
}

func TestLocalResearchFindsGoalsAndProgressOutsideRecentWindows(t *testing.T) {
	s, ctx, w, p, _, g := localResearchFixture(t)
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `WITH RECURSIVE series(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM series WHERE n<45) INSERT INTO goals(session_id,goal_id,body,status)
 SELECT ?1,'filler-goal-'||n,'Unrelated newer goal','active' FROM series`, w.SessionID)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `WITH RECURSIVE series(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM series WHERE n<65) INSERT INTO goal_entries(session_id,goal_id,entry_id,body)
 SELECT ?1,'filler-goal-1','filler-entry-'||n,'Unrelated newer progress' FROM series`, w.SessionID)
		if err != nil {
			return err
		}
		return nil
	}))
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "quiet"}))
	w, p = observationAt(t, s, p.ObservedAt.Add(4*time.Hour), true)
	for _, recent := range p.Goals {
		if recent.ID == g.ID {
			t.Fatal("target still in recent goals")
		}
	}
	for _, recent := range p.Progress {
		if recent.ID == "old-progress" {
			t.Fatal("target still in recent progress")
		}
	}
	result := addLocalSearch(t, s, ctx, w, &p, proactivitydata.LocalQuery{Kind: "goals", GoalID: g.ID})
	if len(result.Sources) != 1 || result.Sources[0].Goal.ID != g.ID {
		t.Fatal("old goal not found")
	}
	result = addLocalSearch(t, s, ctx, w, &p, proactivitydata.LocalQuery{Kind: "progress", GoalID: g.ID, Text: "chapter"})
	if len(result.Sources) != 1 || result.Sources[0].Progress.ID != "old-progress" {
		t.Fatal("old progress not found")
	}
	sqltest.Require(t, s.ValidateProactiveSources(ctx, w, p))
}

func TestLocalResearchDeliveryRecoveryDoesNotRestoreChangedSources(t *testing.T) {
	s, ctx, w, p, old, _ := localResearchFixture(t)
	addLocalSearch(t, s, ctx, w, &p, proactivitydata.LocalQuery{Kind: "messages", Text: "Atlas"})
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, localOffer(p, old), proactivitydata.Selection{Keys: []string{"atlas:compare"}, Reason: "useful"}))
	first, _, err := s.ClaimProactiveDelivery(ctx, time.Now())
	sqltest.Require(t, err)
	if first.Key == "" {
		t.Fatal("initial delivery not claimed")
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE proactivity_delivery_turns SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 minute') || '000000+00:00') WHERE delivery_id=?1`, first.Key)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE messages SET body=body || ' changed during shutdown' WHERE message_id=?1`, old)
	sqltest.Require(t, err)
	recovered, _, err := s.ClaimProactiveDelivery(ctx, time.Now())
	sqltest.Require(t, err)
	if recovered.Key != "" {
		t.Fatal("restored stale delivery packet")
	}
	var status string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM proactivity_opportunities`).Scan(&status))
	if status != "stale" {
		t.Fatal(status)
	}
	if err = s.ValidateProactiveDeliverySnapshot(ctx, first); err == nil {
		t.Fatal("old delivery snapshot still valid")
	}
}

func TestLocalResearchDisplaySnapshotDoesNotBlockGoalWriter(t *testing.T) {
	s, ctx, w, _, _, first := localResearchFixture(t)
	second, err := s.CreateGoal(ctx, w.SessionID, goalsdata.Creation{Body: "A second objective"})
	sqltest.Require(t, err)
	first, err = transaction.ScanGoal(s.Pool.QueryRowContext(ctx, transaction.GoalByID, w.SessionID, first.ID))
	sqltest.Require(t, err)
	second, err = transaction.ScanGoal(s.Pool.QueryRowContext(ctx, transaction.GoalByID, w.SessionID, second.ID))
	sqltest.Require(t, err)
	bindings := []*proactivitydata.LocalResearch{
		{Version: 1, Baseline: []proactivitydata.LocalSource{proactivitydata.LocalGoalSource(w.SessionID, first)}},
		{Version: 1, Baseline: []proactivitydata.LocalSource{proactivitydata.LocalGoalSource(w.SessionID, second)}},
	}
	var ids []string
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		for i, local := range bindings {
			idea := sqltest.PersonalizedFixture()
			idea.Key = fmt.Sprintf("snapshot-card-%d", i)
			ids = append(ids, ideasstore.PersonalizedIdeaID(w.SessionID, idea.Key))
			if err := ideasstore.ApplyProactiveIdeasWithConnectors(ctx, tx, w.SessionID, []ideasdata.Proposal{idea}, time.Now(), proactivitydata.Packet{SessionID: w.SessionID, LocalResearch: local}); err != nil {
				return err
			}
		}
		return nil
	}))
	writer, err := s.BeginTx(ctx, nil)
	sqltest.Require(t, err)
	defer writer.Rollback()
	_, err = writer.ExecContext(ctx, `UPDATE goals SET summary='new second state' WHERE session_id=?1 AND goal_id=?2`, w.SessionID, second.ID)
	sqltest.Require(t, err)
	check, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	catalog, err := s.IdeaCatalog(check)
	sqltest.Require(t, err)
	if len(catalog) != 3 {
		t.Fatal("catalog must read committed pre-write snapshot", len(catalog))
	}
	for _, id := range ids {
		_, err = s.IdeaDetail(check, id)
		sqltest.Require(t, err)
	}
	_, err = writer.ExecContext(ctx, `UPDATE goals SET summary='new first state' WHERE session_id=?1 AND goal_id=?2`, w.SessionID, first.ID)
	sqltest.Require(t, err)
	sqltest.Require(t, writer.Commit())
	for _, id := range ids {
		if _, err = s.IdeaDetail(ctx, id); !errors.Is(err, recorderr.ErrNotFound) {
			t.Fatal("fresh display reused old snapshot", err)
		}
	}
}

func TestLocalResearchDisplayCacheStaysInOneReadSnapshot(t *testing.T) {
	s, ctx, w, _, _, first := localResearchFixture(t)
	second, err := s.CreateGoal(ctx, w.SessionID, goalsdata.Creation{Body: "Second snapshot objective"})
	sqltest.Require(t, err)
	first, err = transaction.ScanGoal(s.Pool.QueryRowContext(ctx, transaction.GoalByID, w.SessionID, first.ID))
	sqltest.Require(t, err)
	second, err = transaction.ScanGoal(s.Pool.QueryRowContext(ctx, transaction.GoalByID, w.SessionID, second.ID))
	sqltest.Require(t, err)
	a := &proactivitydata.LocalResearch{Version: 1, Baseline: []proactivitydata.LocalSource{proactivitydata.LocalGoalSource(w.SessionID, first)}}
	b := &proactivitydata.LocalResearch{Version: 1, Baseline: []proactivitydata.LocalSource{proactivitydata.LocalGoalSource(w.SessionID, second)}}
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	sqltest.Require(t, err)
	defer tx.Rollback()
	snapshot := ideasstore.LocalSnapshotTransaction(tx)
	sqltest.Require(t, transaction.LocalResearchCurrent(ctx, snapshot, w.SessionID, a))
	_, err = s.Pool.ExecContext(ctx, `UPDATE goals SET summary='changed after snapshot' WHERE session_id=?1 AND goal_id IN (SELECT value FROM json_each(?2))`, w.SessionID, common.JsonArray([]string{first.ID, second.ID}))
	sqltest.Require(t, err)
	sqltest.Require(t, transaction.LocalResearchCurrent(ctx, snapshot, w.SessionID, b))
	sqltest.Require(t, transaction.LocalResearchCurrent(ctx, snapshot, w.SessionID, a))
	sqltest.Require(t, tx.Commit())
	if err := s.LocalResearchCurrent(ctx, w.SessionID, a); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal("new snapshot reused old source", err)
	}
	if err := s.LocalResearchCurrent(ctx, w.SessionID, b); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal("new snapshot reused old source", err)
	}
}
