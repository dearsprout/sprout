package integration_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func proactiveMessage(t *testing.T, s *sqlite.Store, sid, text string, at time.Time) string {
	t.Helper()
	id := recorderr.NewID()
	sqltest.Require(t, s.Write(t.Context(), func(tx *common.Tx) error {
		return transaction.AppendEventAt(t.Context(), tx, sid, "", "message.created", text, "user", nil, id, at)
	}))
	return id
}

// Keep source expiries and leases on the real clock. Shift only the test
// instance's zone to place its first observation at 08:xx local time.
func setObservationMorning(t *testing.T, s *sqlite.Store) *time.Location {
	t.Helper()
	offset := time.Now().UTC().Hour() - 8
	if offset > 12 {
		offset -= 24
	}
	name := fmt.Sprintf("Etc/GMT%+d", offset)
	zone, err := time.LoadLocation(name)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(t.Context(), "UPDATE user_settings SET time_zone=?, revision=revision+1", name)
	sqltest.Require(t, err)
	return zone
}

func proactiveFixture(t *testing.T) (*sqlite.Store, context.Context, workdata.Work, proactivitydata.Packet) {
	t.Helper()
	return proactiveFixtureAt(t, time.Now())
}

func proactiveFixtureAt(t *testing.T, at time.Time) (*sqlite.Store, context.Context, workdata.Work, proactivitydata.Packet) {
	t.Helper()
	s, ctx := sqltest.Database(t)
	setObservationMorning(t, s)
	p, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, p.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	proactiveMessage(t, s, p.ID, "I finished chapter one. Help me compare the next two study plans.", at.Add(-20*time.Minute))
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, at))
	w, err := s.Claim(ctx, "fixture", time.Minute)
	sqltest.Require(t, err)
	if w.Kind != proactivitydata.WorkKind {
		t.Fatalf("wrong work %s", w.Kind)
	}
	packet, err := s.ProactivePacket(ctx, w)
	sqltest.Require(t, err)
	return s, ctx, w, packet
}

func proactiveOffer(p proactivitydata.Packet) proactivitydata.Proposal {
	at := time.Now()
	if at.Before(p.ObservedAt) {
		at = p.ObservedAt
	}
	return proactivitydata.Proposal{Opportunities: []proactivitydata.Opportunity{{Key: "study:compare", Kind: "offer", Text: "I prepared a comparison of the two study plans.", Reason: "A concrete requested comparison", Evidence: []proactivitydata.Citation{{MessageID: p.Messages[0].ID, Quote: "Help me compare the next two study plans."}}, ExpiresAt: at.Add(time.Hour)}}}
}

func TestProactivityModelBackoffAcrossRestart(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	at := p.ObservedAt
	for i, step := range []struct {
		reason string
		wait   time.Duration // From settlement, 0 means only the original admission window.
	}{
		{"background preparation unavailable after retries", 30 * time.Minute},
		{"background evidence changed", 0},
		{"quota_exhausted", time.Hour},
		{"retry_after_exceeded", 2 * time.Hour},
		{"background preparation unavailable after retries", 4 * time.Hour},
		{"quota_exhausted", 6 * time.Hour},
		{"quota_exhausted", 6 * time.Hour},
		{"", 0},
		{"background preparation unavailable after retries", 30 * time.Minute},
	} {
		sqltest.Require(t, s.Finish(ctx, w, "", step.reason))
		settled := at.Add(5 * time.Minute)
		_, err := s.Pool.ExecContext(ctx, "UPDATE work_items SET terminalized_at=? WHERE work_id=?", common.TimeBind(settled), w.ID)
		sqltest.Require(t, err)
		if i == 3 {
			s.Close()
			s, err = sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
			sqltest.Require(t, err)
			defer s.Close()
			sqltest.Require(t, s.Migrate(ctx))
			manual, err := s.Submit(ctx, workdata.Submission{SessionID: w.SessionID, Text: "手动查看进展", Model: "fixture"})
			sqltest.Require(t, err)
			claimed, err := s.Claim(ctx, "user", time.Minute)
			sqltest.Require(t, err)
			if claimed.ID != manual.ID {
				t.Fatal("manual work blocked during automatic backoff")
			}
			sqltest.Require(t, s.Finish(ctx, claimed, "", ""))
		}
		proactiveMessage(t, s, w.SessionID, fmt.Sprintf("补充进展 %d", i), settled)
		at = at.Add(30 * time.Minute)
		if step.reason == "" {
			at = at.Add(150 * time.Minute)
		}
		if settled.Add(step.wait).After(at) {
			at = settled.Add(step.wait)
		}
		sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, at.Add(-time.Second)))
		if _, err := s.Claim(ctx, "early", time.Minute); !errors.Is(err, job.ErrNoWork) {
			t.Fatalf("round %d admitted early: %v", i, err)
		}
		sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, at))
		w, err = s.Claim(ctx, "next", time.Minute)
		if err != nil || w.Kind != proactivitydata.WorkKind {
			t.Fatalf("round %d not admitted at %s: %s %v", i, at, w.Kind, err)
		}
	}
}

func TestProactivityDurableQuietDeliveryAndInternalVisibility(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	if _, err := s.WorkByID(ctx, w.SessionID, w.ID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("internal work exposed: %v", err)
	}
	proposal := proactiveOffer(p)
	acceptLegacyDelivery(t, s)
	sel := proactivitydata.Selection{Keys: []string{proposal.Opportunities[0].Key}, Reason: "Useful requested outcome"}
	when := time.Now().Add(10 * time.Minute)
	proposal.Opportunities[0].NotBefore = &when
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proposal, sel))
	sqltest.Require(t, s.Tick(ctx, time.Now()))
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now()))
	msgs, err := s.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
	if len(msgs) != 1 {
		t.Fatalf("sent before requested time: %+v", msgs)
	}
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, when.Add(time.Second)))
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, when.Add(2*time.Second)))
	msgs, err = s.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
	if len(msgs) != 2 || msgs[1].Text != proposal.Opportunities[0].Text {
		t.Fatalf("delivery %+v", msgs)
	}
	var status, actual string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status,actual_delivered_text FROM proactivity_opportunities`).Scan(&status, &actual))
	if status != "delivered" || actual != proposal.Opportunities[0].Text {
		t.Fatal(status, actual)
	}
	if err := s.FinishProactivity(ctx, w, p, proposal, sel); !errors.Is(err, job.ErrLease) {
		t.Fatalf("replay %v", err)
	}
	var publicWork int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM chat_events e JOIN session_events se USING(event_seq) WHERE se.session_id=?1 AND e.kind='work'`, w.SessionID).Scan(&publicWork))
	if publicWork != 0 {
		t.Fatal("internal activity exposed")
	}
}

func TestProactivityStaleApplyAndDelivery(t *testing.T) {
	for _, beforeApply := range []bool{true, false} {
		t.Run(map[bool]string{true: "before_apply", false: "before_delivery"}[beforeApply], func(t *testing.T) {
			s, ctx, w, p := proactiveFixture(t)
			proposal := proactiveOffer(p)
			reviews := 0
			s.SetProactiveDeliveryReviewer(func(_ context.Context, current proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
				reviews++
				if len(current.Context.Messages) != 2 || current.Context.Messages[1].Text != "Already handled. Do not follow up." {
					t.Error("delivery review did not receive the new user cancellation")
				}
				return proactivitydata.DeliveryDecision{}, nil
			})
			sel := proactivitydata.Selection{Keys: []string{"study:compare"}, Reason: "Useful"}
			if !beforeApply {
				sqltest.Require(t, s.FinishProactivity(ctx, w, p, proposal, sel))
			}
			proactiveMessage(t, s, w.SessionID, "Already handled. Do not follow up.", time.Now())
			if beforeApply {
				sqltest.Require(t, s.FinishProactivity(ctx, w, p, proposal, sel))
			}
			sqltest.Require(t, s.Tick(ctx, time.Now().Add(time.Minute)))
			sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now().Add(time.Minute)))
			msgs, err := s.Messages(ctx, w.SessionID, 100)
			sqltest.Require(t, err)
			if len(msgs) != 2 {
				t.Fatalf("stale text sent: %+v", msgs)
			}
			var status string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM proactivity_opportunities`).Scan(&status))
			if status != "suppressed" || reviews != 1 {
				t.Fatalf("state=%s reviews=%d", status, reviews)
			}
		})
	}
}

func TestProactivityObservationDedupAndGoalIdeaTransaction(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	g, err := s.CreateGoal(ctx, w.SessionID, goalsdata.Creation{Body: "Study two chapters"})
	sqltest.Require(t, err)
	// The next observation must still see a goal created during this pass.
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "No output"}))
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(24*time.Hour)))
	w, err = s.Claim(ctx, "fixture2", time.Minute)
	sqltest.Require(t, err)
	p, err = s.ProactivePacket(ctx, w)
	sqltest.Require(t, err)
	idea := sqltest.PersonalizedFixture()
	idea.EvidenceMessageIDs = []string{p.Messages[0].ID}
	idea = reviewedLegacyIdea(t, idea)
	proposal := proactivitydata.Proposal{Ideas: []ideasdata.Proposal{idea}}
	sel := proactivitydata.Selection{IdeaKeys: []string{idea.Key}, Reason: "Confirmed progress and prepared document"}
	w = claimDaily(t, s, w)
	sqltest.Require(t, s.FinishIdeas(ctx, w, p, proposal, sel))
	got, err := s.Goal(ctx, w.SessionID, g.ID)
	sqltest.Require(t, err)
	if got.Summary != g.Summary || got.Revision != g.Revision {
		t.Fatalf("user goal overwritten %+v", got)
	}
	catalog, err := s.IdeaCatalog(ctx)
	sqltest.Require(t, err)
	if len(catalog) != 2 {
		t.Fatalf("catalog %+v", catalog)
	}
	var apps int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM sessions a JOIN session_settings s USING(session_id) WHERE s.kind='app'`).Scan(&apps))
	if apps != 0 {
		t.Fatal("prepared idea auto-executed")
	}
	var packet proactivitydata.Packet
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		var e error
		packet, e = ideasstore.ProactivePacket(ctx, tx, w.SessionID, time.Now())
		return e
	}))
	if len(packet.Progress) != 1 || len(packet.IdeaHistory) != 1 {
		t.Fatalf("missing bookkeeping context %+v", packet)
	}
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(28*time.Hour)))
	if _, err := s.Claim(ctx, "fixture3", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatalf("unchanged context was mistaken for a new user fact: %v", err)
	}
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(48*time.Hour)))
	due, err := s.Claim(ctx, "due", time.Minute)
	sqltest.Require(t, err)
	if due.Kind != "proactivity" || admittedDay(t, s) == "" {
		t.Fatal("scheduled observation must reserve the new local day")
	}
}

func TestProactivityPrimarySwitchAndLeaseRecovery(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	proposal := proactiveOffer(p)
	acceptLegacyDelivery(t, s)
	sel := proactivitydata.Selection{Keys: []string{"study:compare"}, Reason: "Useful"}
	_, err := s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, w.ID)
	sqltest.Require(t, err)
	recovered, err := s.Claim(ctx, "replacement", time.Minute)
	sqltest.Require(t, err)
	if err := s.FinishProactivity(ctx, w, p, proposal, sel); !errors.Is(err, job.ErrLease) {
		t.Fatal("stale lease applied", err)
	}
	sqltest.Require(t, s.FinishProactivity(ctx, recovered, p, proposal, sel))
	_, err = s.Pool.ExecContext(ctx, `UPDATE session_settings SET is_primary=false WHERE session_id=?1`, w.SessionID)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Tick(ctx, time.Now().Add(time.Minute)))
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now().Add(time.Minute)))
	msgs, err := s.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
	if len(msgs) != 1 {
		t.Fatal("old primary got late delivery")
	}
}

func TestProactivityIdeaRetirement(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	idea := sqltest.PersonalizedFixture()
	idea.EvidenceMessageIDs = []string{p.Messages[0].ID}
	idea = reviewedLegacyIdea(t, idea)
	w = claimDaily(t, s, w)
	sqltest.Require(t, s.FinishIdeas(ctx, w, p, proactivitydata.Proposal{Ideas: []ideasdata.Proposal{idea}}, proactivitydata.Selection{IdeaKeys: []string{idea.Key}, Reason: "Grounded ongoing request"}))
	id := proactiveMessage(t, s, w.SessionID, "I completed the comparison; discard the old weekend draft.", time.Now())
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(24*time.Hour)))
	w, err := s.Claim(ctx, "next", time.Minute)
	sqltest.Require(t, err)
	p, err = s.ProactivePacket(ctx, w)
	sqltest.Require(t, err)
	ev := []proactivitydata.Citation{{MessageID: id, Quote: "I completed the comparison; discard the old weekend draft."}}
	w = claimDaily(t, s, w)
	sqltest.Require(t, s.FinishIdeas(ctx, w, p, proactivitydata.Proposal{RetireIdeas: []proactivitydata.IdeaRetirement{{Key: idea.Key, Evidence: ev}}}, proactivitydata.Selection{RetireIdeaKeys: []string{idea.Key}, Reason: "Newer explicit user completion"}))
	catalog, err := s.IdeaCatalog(ctx)
	sqltest.Require(t, err)
	if len(catalog) != 1 {
		t.Fatal("retired idea still active")
	}
	msgs, err := s.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
	if len(msgs) != 2 {
		t.Fatal("silent bookkeeping sent chat")
	}
}

func TestProactivityLegacyResearchRechecksBeforeDelivery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	proactiveMessage(t, s, primary.ID, "I need help with this plan", time.Now().Add(-5*time.Minute))
	_, err = s.Submit(ctx, workdata.Submission{SessionID: primary.ID, Kind: "research", Text: "Check new evidence"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "research", time.Minute)
	sqltest.Require(t, err)
	_, err = s.ResearchContext(ctx, w)
	sqltest.Require(t, err)
	sqltest.Require(t, s.FinishResearch(ctx, w, "This is the old suggestion", "A useful change"))
	proactiveMessage(t, s, primary.ID, "No need, already handled", time.Now())
	sqltest.Require(t, s.Tick(ctx, time.Now().Add(time.Minute)))
	msgs, err := s.Messages(ctx, primary.ID, 100)
	sqltest.Require(t, err)
	if len(msgs) != 2 {
		t.Fatalf("stale legacy research delivered %+v", msgs)
	}
}

func TestIdeaFeedbackSteersNextObservation(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	card := sqltest.PersonalizedFixture()
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		return ideasstore.ApplyProactiveIdeas(ctx, tx, w.SessionID, []ideasdata.Proposal{card}, time.Now())
	}))
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "quiet"}))
	id := ideasstore.PersonalizedIdeaID(w.SessionID, card.Key)
	const builtin = "short-story-practice"
	sqltest.Require(t, s.FeedbackIdea(ctx, id, ideasdata.FeedbackInput{Kind: "feedback_up", Reason: "private"}))
	sqltest.Require(t, s.FeedbackIdea(ctx, builtin, ideasdata.FeedbackInput{Kind: "feedback_down"}))
	at := time.Now().Add(4 * time.Hour)
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, at))
	next, err := s.Claim(ctx, "second", time.Minute)
	sqltest.Require(t, err)
	current, err := s.ProactivePacket(ctx, next)
	sqltest.Require(t, err)
	model := proactivity.ModelPacket(current)
	if current.Signature == p.Signature || len(model.IdeaHistory) != 1 || model.IdeaHistory[0].Summary.ID != id ||
		model.IdeaFeedback[id] != "feedback_up" || model.IdeaFeedback[builtin] != "feedback_down" {
		t.Fatal("missing direction change", model.IdeaFeedback)
	}
	sqltest.Require(t, s.FinishProactivity(ctx, next, current, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "quiet"}))
	current.IdeaHistory[0].Key = "withheld:private"
	current.Ideas = nil
	if len(proactivity.ModelPacket(current).IdeaFeedback) != 0 {
		t.Fatal("withheld idea leaked through feedback")
	}
	list, err := s.IdeaCatalog(ctx)
	sqltest.Require(t, err)
	if len(list) != 1 || list[0].ID != id {
		t.Fatal(list)
	}
	sqltest.Require(t, s.FeedbackIdea(ctx, id, ideasdata.FeedbackInput{Kind: "feedback_down"}))
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, at.Add(4*time.Hour)))
	changed, err := s.Claim(ctx, "third", time.Minute)
	sqltest.Require(t, err)
	changedPacket, err := s.ProactivePacket(ctx, changed)
	sqltest.Require(t, err)
	if proactivity.ModelPacket(changedPacket).IdeaFeedback[id] != "feedback_down" {
		t.Fatal("the old vote survived a change of direction")
	}
	list, err = s.IdeaCatalog(ctx)
	sqltest.Require(t, err)
	if len(list) != 0 {
		t.Fatal("negative feedback did not suppress both cards", list)
	}
}

func TestProactiveAdmissionIgnoresBackgroundWrites(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	sid := w.SessionID
	tick := func(hours int) {
		t.Helper()
		sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, p.ObservedAt.Add(time.Duration(hours)*time.Hour)))
	}
	quiet := func() {
		t.Helper()
		if _, err := s.Claim(ctx, "unexpected", time.Minute); !errors.Is(err, job.ErrNoWork) {
			t.Fatalf("admitted without new user facts: %v", err)
		}
	}
	settle := func() {
		t.Helper()
		sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "quiet"}))
	}
	settle()
	tick(4)
	quiet()
	memory := "preference A"
	s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
		return proactivitydata.UserContext{Soul: memory, Memory: memory}, nil
	})
	g, err := s.CreateGoal(ctx, sid, goalsdata.Creation{Body: "original"})
	sqltest.Require(t, err)
	tick(4)
	w, err = s.Claim(ctx, "goal", time.Minute)
	sqltest.Require(t, err)
	p, err = s.ProactivePacket(ctx, w)
	sqltest.Require(t, err)
	settle()
	sqltest.Require(t, s.TickGoalBookkeeping(ctx, []string{"fixture"}, time.Now()))
	bw, err := s.Claim(ctx, "bookkeeping", time.Minute)
	sqltest.Require(t, err)
	l, err := s.LoadBookkeeping(ctx, bw, time.Now())
	sqltest.Require(t, err)
	before := l.Inventory[0]
	after := before.Goal
	after.Summary = "rewritten summary"
	sqltest.Require(t, s.CommitBookkeeping(ctx, bw, l, []goalsdata.Posting{{Before: before, After: after, Reviewed: true}}))
	changed, err := s.Goal(ctx, sid, g.ID)
	sqltest.Require(t, err)
	if changed.Revision == g.Revision || changed.Summary != after.Summary {
		t.Fatal("no background update")
	}
	tick(4)
	quiet()
	memory = " preference  A\n"
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		return transaction.AppendEventAt(ctx, tx, sid, "", "message.created", "automatic delivery", "assistant", nil, "", time.Now())
	}))
	tick(4)
	quiet()
	memory = "preference B"
	tick(4)
	w, err = s.Claim(ctx, "memory", time.Minute)
	sqltest.Require(t, err)
	p, err = s.ProactivePacket(ctx, w)
	sqltest.Require(t, err)
	settle()
	_, err = s.AppendGoalEntry(ctx, sid, g.ID, "manual", "genuine progress")
	sqltest.Require(t, err)
	tick(4)
	w, err = s.Claim(ctx, "progress", time.Minute)
	sqltest.Require(t, err)
	p, err = s.ProactivePacket(ctx, w)
	sqltest.Require(t, err)
	if p.Trigger == nil || proactivity.ModelPacket(p).Trigger != nil {
		t.Fatal("admission metadata missing or exposed")
	}
	settle()
	tick(4)
	quiet()
}

func TestProactivityRetryUnchangedAndPendingFacts(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	reasons := []string{proactivitydata.PreparationExhausted, proactivitydata.EvidenceChanged}
	for i, reason := range reasons {
		sqltest.Require(t, s.Finish(ctx, w, "", reason))
		if i == 1 {
			proactiveMessage(t, s, w.SessionID, "additional evidence", time.Now())
		}
		sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(time.Duration(i+1)*4*time.Hour)))
		next, err := s.Claim(ctx, "retry", time.Minute)
		sqltest.Require(t, err)
		current, err := s.ProactivePacket(ctx, next)
		sqltest.Require(t, err)
		if current.Messages[0].ID != p.Messages[0].ID || len(current.Messages) != i+1 {
			t.Fatal("lost unevaluated facts")
		}
		w, p = next, current
	}
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "quiet"}))
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(12*time.Hour)))
	if _, err := s.Claim(ctx, "repeat", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatal(err)
	}
}

func TestAutomaticProactivityQuietWindow(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, sid.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	setObservationMorning(t, s)
	at := time.Now().UTC()
	proactiveMessage(t, s, sid.ID, "question", at.Add(-time.Minute))
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		return transaction.AppendEventAt(ctx, tx, sid.ID, "", "message.created", "reply", "assistant", nil, "", at)
	}))
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, at.Add(14*time.Minute)))
	if _, err := s.Claim(ctx, "early", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatalf("early: %v", err)
	}
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, at.Add(15*time.Minute)))
	w, err := s.Claim(ctx, "ready", time.Minute)
	sqltest.Require(t, err)
	if w.Kind != proactivitydata.WorkKind {
		t.Fatal(w.Kind)
	}
}

func TestProactivityEvidenceChangeKeepsPendingFacts(t *testing.T) {
	s, ctx, w, _ := proactiveFixture(t)
	sqltest.Require(t, s.Finish(ctx, w, "", proactivitydata.EvidenceChanged))
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(4*time.Hour)))
	if _, err := s.Claim(ctx, "restart", time.Minute); err != nil {
		t.Fatal("facts from an invalidated round were dropped:", err)
	}
}
