package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func round17PrivateDatabase(t *testing.T) {
	t.Helper()
	// database(t) always owns a fresh SQLite file beneath t.TempDir().
}

func round17Next(t *testing.T, s *sqlite.Store, ctx context.Context, step int) (workdata.Work, proactivitydata.Packet) {
	t.Helper()
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(time.Duration(step)*24*time.Hour)))
	w, err := s.Claim(ctx, "r17-next", time.Minute)
	sqltest.Require(t, err)
	p, err := s.ProactivePacket(ctx, w)
	sqltest.Require(t, err)
	return w, p
}

func round17SharedProposal(t *testing.T, p proactivitydata.Packet) (proactivitydata.Proposal, proactivitydata.Selection) {
	t.Helper()
	i := sqltest.PersonalizedFixture()
	i.EvidenceMessageIDs = []string{p.Messages[0].ID}
	i = reviewedLegacyIdea(t, i)
	o := proactiveOffer(p).Opportunities[0]
	return proactivitydata.Proposal{Ideas: []ideasdata.Proposal{i}, Opportunities: []proactivitydata.Opportunity{o}}, proactivitydata.Selection{IdeaKeys: []string{i.Key}, Keys: []string{o.Key}, Reason: "One explicit user fact supports a prepared card and delivery candidate"}
}

func TestR17PreparedSharedFactLateChangeIsAtomic(t *testing.T) {
	for _, variant := range []string{"new_refusal", "goal_revision", "recovered_cross_session"} {
		t.Run(variant, func(t *testing.T) {
			round17PrivateDatabase(t)
			s, ctx, w, p := proactiveFixture(t)
			w = claimDaily(t, s, w)
			proposal, selection := round17SharedProposal(t, p)
			checkpoint, _ := json.Marshal(map[string]any{"version": 8, "stage": "prepared", "packet": p, "proposal": proposal, "selection": selection})
			sqltest.Require(t, s.SaveObservation(ctx, w, checkpoint))
			if variant == "new_refusal" {
				proactiveMessage(t, s, w.SessionID, "Do not compare the study plans. I no longer want this.", time.Now())
			}
			if variant == "goal_revision" {
				_, err := s.CreateGoal(ctx, w.SessionID, goalsdata.Creation{Body: "A new user-authored goal changes this snapshot"})
				sqltest.Require(t, err)
			}
			if variant == "recovered_cross_session" {
				side, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Other conversation", Kind: chatdata.SessionSideChat})
				sqltest.Require(t, err)
				_, err = s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, w.ID)
				sqltest.Require(t, err)
				reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
				sqltest.Require(t, err)
				defer reopened.Close()
				recovered, err := reopened.Claim(ctx, "recovered", time.Minute)
				sqltest.Require(t, err)
				if recovered.Resume == nil || len(recovered.Resume.Records["ideas"]) == 0 {
					t.Fatal("prepared checkpoint lost across reopen")
				}
				if err = s.FinishIdeas(ctx, w, p, proposal, selection); !errors.Is(err, job.ErrLease) {
					t.Fatalf("old worker applied after recovery: %v", err)
				}
				cross := p
				cross.SessionID = side.ID
				if err = reopened.FinishIdeas(ctx, recovered, cross, proposal, selection); !errors.Is(err, recorderr.ErrInvalid) {
					t.Fatalf("cross-session packet accepted: %v", err)
				}
				proactiveMessage(t, reopened, w.SessionID, "Stop this comparison after recovery.", time.Now())
				s, w = reopened, recovered
			}
			sqltest.Require(t, s.FinishIdeas(ctx, w, p, proposal, selection))
			var tracking, cards, offers, evidence int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM goals WHERE source='assistant_tracking'),(SELECT count(*) FROM ideas),(SELECT count(*) FROM proactivity_opportunities),(SELECT count(*) FROM goal_evidence_records)`).Scan(&tracking, &cards, &offers, &evidence))
			if tracking != 0 || cards != 0 || offers != 1 || evidence != 0 {
				t.Fatalf("expected only a pending offer for current conversation review: %d/%d/%d/%d", tracking, cards, offers, evidence)
			}
			var pending bool
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT is_pending FROM idea_schedules`).Scan(&pending))
			if !pending {
				t.Fatal("discarded ideas were recorded as handled")
			}
			if _, _ = observationAt(t, s, p.ObservedAt.Add(24*time.Hour), true); admittedDay(t, s) <= completedDay(t, s) {
				t.Fatal("discarded ideas not retried the next day")
			}
		})
	}
}

func TestR17RefusalOverridesOldMemoryAtRecoveredDelivery(t *testing.T) {
	round17PrivateDatabase(t)
	s, ctx, w, p := proactiveFixture(t)
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "Install synthetic private source"}))
	source := func() (proactivitydata.UserContext, error) {
		return proactivitydata.UserContext{Memory: "User historically likes study plan comparison. PRIVATE_R17_482619"}, nil
	}
	s.SetBackgroundContextSource(source)
	w, p = round17Next(t, s, ctx, 1)
	w = claimDaily(t, s, w)
	proposal, selection := round17SharedProposal(t, p)
	sqltest.Require(t, s.FinishIdeas(ctx, w, p, proposal, selection))
	proactiveMessage(t, s, w.SessionID, "I refuse the study plan comparison. Do not send it.", time.Now())
	reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	reopened.SetBackgroundContextSource(source)
	reviews := 0
	reopened.SetProactiveDeliveryReviewer(func(_ context.Context, current proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error) {
		reviews++
		if current.Context.UserContext == nil || !strings.Contains(current.Context.UserContext.Memory, "historically") {
			t.Error("old memory not preserved for conflict test")
		}
		if len(current.Context.Messages) != 2 || current.Context.Messages[1].Text != "I refuse the study plan comparison. Do not send it." {
			t.Error("newer refusal not present in actual recovered snapshot")
		}
		return proactivitydata.DeliveryDecision{}, nil // explicit synthetic semantic decision, not a model call
	})
	sqltest.Require(t, reopened.DispatchProactiveDelivery(ctx, time.Now().Add(time.Minute)))
	sqltest.Require(t, reopened.DispatchProactiveDelivery(ctx, time.Now().Add(2*time.Minute)))
	var status string
	sqltest.Require(t, reopened.Pool.QueryRowContext(ctx, `SELECT status FROM proactivity_opportunities`).Scan(&status))
	msgs, err := reopened.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
	if reviews != 1 || status != "suppressed" || len(msgs) != 2 {
		t.Fatalf("reviews=%d status=%s messages=%d", reviews, status, len(msgs))
	}
	t.Log("Recovered store supplied old memory plus new refusal and persisted one suppression; semantic refusal policy is tested separately with real-model fixed case.")
}
