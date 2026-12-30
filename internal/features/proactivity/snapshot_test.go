package proactivity

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

func TestPacketUsesFullFactsBeforeBoundingDisplay(t *testing.T) {
	text := strings.Repeat("文", 3000)
	p := data.Packet{SessionID: "s", LocalResearch: &data.LocalResearch{}, Messages: []data.Message{{ID: "new", Text: text}, {ID: "old"}}}
	PrepareContext(&p)
	if p.Messages[0].ID != "old" || !utf8.ValidString(p.Messages[1].Text) || len(p.Messages[1].Text) != 3999 || p.LocalResearch.Baseline[0].Digest != data.LocalMessageSource("s", data.Message{ID: "new", Text: text}).Digest {
		t.Fatal("wrong evidence or display order")
	}
	snapshot, memory := ContextSnapshot(data.UserContext{Memory: strings.Repeat("a", 24576) + " final"}, nil)
	if len(snapshot.Memory) != 24576 || memory == memoryDigest(snapshot.Memory) {
		t.Fatal("lost fact beyond display limit")
	}
}

func TestSelectionKeepsPreviouslyEvaluatedSourcesAndDeliveryDeadline(t *testing.T) {
	p := data.Packet{ConnectorSources: []data.ConnectorSource{{ID: "new"}}, Evaluation: &data.Evaluation{Sources: []string{"old", "new"}}}
	if !slices.Equal(NextEvaluation(p).Sources, []string{"new", "old"}) {
		t.Fatal("lost evaluated sources")
	}
	now := time.Unix(100, 0)
	later := now.Add(time.Minute)
	o := data.Opportunity{Key: "a", NotBefore: &later, ExpiresAt: later}
	s := data.PreparedSelection{Packet: p, Selected: []data.Opportunity{o}}
	for _, tc := range []struct {
		at   time.Time
		want string
	}{{now, "pending"}, {later, "expired"}} {
		plan, err := PlanDelivery(s, o, func() time.Time { return tc.at })
		if err != nil || plan.State != tc.want || len(plan.Connectors) != 1 || !DeliveryTime(o, tc.at).Equal(later) {
			t.Fatalf("plan %+v err %v", plan, err)
		}
	}
}
