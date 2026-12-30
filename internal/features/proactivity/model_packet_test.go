package proactivity

import (
	"encoding/json"
	"strings"
	"testing"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

func TestModelPacketDropsHostBookkeepingWithoutChangingCheckpoint(t *testing.T) {
	p := proactivitydata.Packet{Signature: "private-signature", ResearchEpoch: 4, Evaluation: &proactivitydata.Evaluation{Core: "private-core"}, ConnectorResolution: &proactivitydata.ConnectorResolution{Denied: 2, ObservedSourceIDs: []string{"private-observation"}}, History: []proactivitydata.Prior{{Key: "withheld:canary", Reason: "private-reason"}, {Key: "real", Text: "visible"}}, IdeaHistory: []proactivitydata.IdeaHistory{{Key: "withheld:idea"}}}
	raw, err := json.Marshal(ModelPacket(p))
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"private-", "withheld:", "connectorResolution", "researchEpoch", "evaluation"} {
		if strings.Contains(string(raw), marker) {
			t.Fatalf("model received %s", marker)
		}
	}
	if p.ConnectorResolution == nil || len(p.History) != 2 || len(p.IdeaHistory) != 1 {
		t.Fatal("projection changed durable packet")
	}
	if proactivitydata.Key("withheld:valid-looking") || proactivitydata.Key("proactive:receipt") || !proactivitydata.Key("real:opportunity") {
		t.Fatal("reserved key handling")
	}
}
