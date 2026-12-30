package proactivity

import (
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	"testing"
)

func TestMaintenanceDoesNotExpandOrdinaryResearch(t *testing.T) {
	p := proactivitydata.Packet{SessionID: "s", LocalResearch: &proactivitydata.LocalResearch{Version: 1, Maintenance: true}}
	if p.Validate(proactivitydata.Proposal{}) == nil {
		t.Fatal("normal packet accepted maintenance-only source budget")
	}
	r := &proactivitydata.LocalResearch{Version: 1, ReviewSources: []proactivitydata.LocalSource{{}}}
	if r.Valid("s") {
		t.Fatal("normal research accepted private review sources")
	}
}
