package proactivity

import (
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	"testing"
	"time"
)

func TestRetirementRequiresNewEvidence(t *testing.T) {
	now := time.Now()
	p := proactivitydata.Packet{SessionID: "s", ObservedAt: now, Messages: []proactivitydata.Message{{ID: "u", Role: "user", Text: "finished", At: now}, {ID: "a", Role: "assistant", Text: "finished", At: now}}, Goals: []goalsdata.Goal{{ID: "user-goal", Status: goalsdata.Active, Source: goalsdata.UserGoal, Revision: 1}, {ID: "tracking", Status: goalsdata.Completed, Source: goalsdata.AssistantTracking, Revision: 2}}}
	ev := []proactivitydata.Citation{{MessageID: "u", Quote: "finished"}}
	p.IdeaHistory = []proactivitydata.IdeaHistory{{Key: "old", Active: true, CreatedAt: now.Add(time.Minute)}}
	retire := proactivitydata.Proposal{RetireIdeas: []proactivitydata.IdeaRetirement{{Key: "old", Evidence: ev}}}
	if p.Validate(retire) == nil {
		t.Fatal("pre-authoring evidence retired card")
	}
	p.IdeaHistory[0].CreatedAt = now.Add(-time.Minute)
	if err := p.Validate(retire); err != nil {
		t.Fatal(err)
	}
}
