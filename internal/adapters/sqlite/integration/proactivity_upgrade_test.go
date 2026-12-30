package integration_test

import (
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func TestProactivityUpgradeUnboundResearchAndOrdinaryReminder(t *testing.T) {
	for _, pending := range []bool{false, true} {
		t.Run(map[bool]string{false: "old_checkpoint", true: "old_outbox"}[pending], func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			p, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			sqltest.Require(t, s.SetSettings(ctx, p.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
			proactiveMessage(t, s, p.ID, "Help compare", time.Now().Add(-5*time.Minute))
			_, err = s.Submit(ctx, workdata.Submission{SessionID: p.ID, Kind: "research", Text: "old research"})
			sqltest.Require(t, err)
			w, err := s.Claim(ctx, "worker", time.Minute)
			sqltest.Require(t, err)
			if pending {
				sqltest.Require(t, s.FinishResearch(ctx, w, "obsolete suggestion", "old accepted result"))
			}
			_, err = s.Pool.ExecContext(ctx, `DELETE FROM research_contexts; DELETE FROM research_delivery_contexts`)
			sqltest.Require(t, err)
			proactiveMessage(t, s, p.ID, "Already done. Stop.", time.Now())
			if !pending {
				sqltest.Require(t, s.FinishResearch(ctx, w, "obsolete suggestion", "old accepted result"))
			}
			_, err = s.CreateTask(ctx, schedulesdata.Task{SessionID: p.ID, Text: "Explicit ordinary reminder", Mode: schedulesdata.TaskReminder, Due: time.Now().Add(-time.Minute)})
			sqltest.Require(t, err)
			sqltest.Require(t, s.Tick(ctx, time.Now()))
			messages, err := s.Messages(ctx, p.ID, 100)
			sqltest.Require(t, err)
			if len(messages) != 3 || messages[2].Text != "Explicit ordinary reminder" {
				t.Fatalf("legacy safety or reminder regression %+v", messages)
			}
		})
	}
}

func TestProactivityDeliveredOutcomeNeverReopens(t *testing.T) {
	s, ctx, w, p := proactiveFixture(t)
	proposal := proactiveOffer(p)
	acceptLegacyDelivery(t, s)
	sel := proactivitydata.Selection{Keys: []string{"study:compare"}, Reason: "Useful"}
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proposal, sel))
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now().Add(time.Minute)))
	id := proactiveMessage(t, s, w.SessionID, "Another fact, same outcome already delivered.", time.Now())
	sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(4*time.Hour)))
	w, err := s.Claim(ctx, "next", time.Minute)
	sqltest.Require(t, err)
	p, err = s.ProactivePacket(ctx, w)
	sqltest.Require(t, err)
	proposal = proactiveOffer(p)
	proposal.Opportunities[0].Evidence = []proactivitydata.Citation{{MessageID: id, Quote: "Another fact"}}
	sqltest.Require(t, s.FinishProactivity(ctx, w, p, proposal, sel))
	sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now().Add(time.Minute)))
	messages, err := s.Messages(ctx, w.SessionID, 100)
	sqltest.Require(t, err)
	if len(messages) != 3 {
		t.Fatal("redelivered old outcome")
	}
}
