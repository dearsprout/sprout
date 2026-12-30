package assistant

import (
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"

	"context"
	"encoding/json"
	"errors"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"

	"os"
	"path/filepath"
	"strings"
	"testing"
)

func capabilityWork() (workdata.Work, proactivitydata.Packet) {
	return workdata.Work{Submission: workdata.Submission{ID: "cap-work", SessionID: "cap-session", Kind: "proactivity"}}, proactivitydata.Packet{SessionID: "cap-session", Messages: []proactivitydata.Message{{ID: "m1", Role: "user", Text: "Use the private-guide workflow."}}}
}
func TestCapabilityResearchTargetsMainBodyAndResumes(t *testing.T) {
	catalogue, attachment := skillFixture(t)
	grantDispatchSkill(t, catalogue)
	if err := os.Remove(attachment); err != nil {
		t.Fatal(err)
	}
	calls := 0
	r := readerContextRuntime(t, func(system, body string) string {
		calls++
		if strings.Contains(body, "Private instruction sentinel") || strings.Contains(body, "Private attachment sentinel") || strings.Contains(body, filepath.Dir(attachment)) {
			t.Error("chooser received private body or path before read")
		}
		switch system {
		case observer.ProactiveCapabilityQueryPrompt(context.Background()):
			return `{"queries":["private-guide","mail"]}`
		case observer.ProactiveCapabilityReadPrompt(context.Background()):
			return `{"skillIds":["private-guide"]}`
		}
		t.Error("unexpected model stage")
		return `{}`
	})
	r.skills = catalogue
	r.store = &proactivePipelineStore{}
	work, packet := capabilityWork()
	packet.ConnectorDefinitions = []connectorcontract.ResearchDefinition{{ID: "mail", Name: "Mail", Registered: true, Connection: "unknown", Consent: "unknown", Access: connectorcontract.Unknown, Methods: []connectorcontract.ResearchMethod{{ID: "send", Name: "Send mail", RequiredScopes: []string{"mail.send"}, DefaultPermission: "ask"}}}}
	var research *proactivitydata.CapabilityResearch
	var durable []byte
	saves := 0
	save := func() error { saves++; var err error; durable, err = json.Marshal(research); return err }
	if err := r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &research, save); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || saves < 4 || research.Status != "complete" || len(research.Documents) != 1 || research.Documents[0].Body != "Private instruction sentinel" || len(research.Uses) != 1 || research.Uses[0].Revision < 1 {
		t.Fatalf("incomplete research: %+v calls=%d", research, calls)
	}
	if len(research.Connectors[1].Definitions) != 1 || research.Connectors[1].Definitions[0].Connection != "unknown" || research.Connectors[1].Definitions[0].Methods[0].ID != "send" {
		t.Fatal("connector definition lost or became connected")
	}
	var resumed *proactivitydata.CapabilityResearch
	if err := json.Unmarshal(durable, &resumed); err != nil {
		t.Fatal(err)
	}
	if err := r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &resumed, save); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatal("completed research reran model")
	}
	resumed.Documents[0].Body = "forged instruction"
	if err := r.Observer().ValidateProactiveCapabilities(t.Context(), work.SessionID, resumed); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal("forged stored body accepted", err)
	}
}
func TestCapabilityResearchResumeRejectsRevocationAndWrongSession(t *testing.T) {
	catalogue, _ := skillFixture(t)
	grant := grantDispatchSkill(t, catalogue)
	calls := 0
	r := readerContextRuntime(t, func(system, body string) string {
		calls++
		if system == observer.ProactiveCapabilityQueryPrompt(context.Background()) {
			return `{"queries":["private-guide"]}`
		}
		return `{"skillIds":["private-guide"]}`
	})
	r.skills = catalogue
	r.store = &proactivePipelineStore{}
	work, packet := capabilityWork()
	var research *proactivitydata.CapabilityResearch
	var durable []byte
	stopped := false
	save := func() error {
		raw, err := json.Marshal(research)
		if err != nil {
			return err
		}
		durable = raw
		if !stopped && len(research.Documents) == 1 {
			stopped = true
			return context.Canceled
		}
		return nil
	}
	if err := r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &research, save); !errors.Is(err, context.Canceled) {
		t.Fatal("did not stop at persisted body", err)
	}
	var resumed *proactivitydata.CapabilityResearch
	if err := json.Unmarshal(durable, &resumed); err != nil {
		t.Fatal(err)
	}
	wrong := work
	wrong.SessionID = "another-session"
	wrongPacket := packet
	wrongPacket.SessionID = wrong.SessionID
	if err := r.Observer().PrepareProactiveCapabilities(t.Context(), wrong, wrongPacket, &resumed, func() error { return nil }); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal("cross-session checkpoint accepted", err)
	}
	if err := r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &resumed, func() error { return nil }); err != nil {
		t.Fatal("healthy partial checkpoint failed to resume", err)
	}
	if resumed.Status != "complete" || calls != 2 || len(resumed.Documents) != 1 {
		t.Fatal("partial resume reread/reselected or lost body")
	}
	if err := revokeDispatchSkill(t.Context(), catalogue, grant); err != nil {
		t.Fatal(err)
	}
	if err := r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &resumed, func() error { return nil }); !errors.Is(err, skills.ErrUnavailable) {
		t.Fatal("revoked stored body reached continuation", err)
	}
	if calls != 2 {
		t.Fatal("model ran after revoke/session mismatch")
	}
}
func TestCapabilityResearchReadDenialIsNotAbsence(t *testing.T) {
	catalogue, _ := skillFixture(t)
	grant := grantDispatchSkill(t, catalogue)
	calls := 0
	r := readerContextRuntime(t, func(system, body string) string {
		calls++
		if system == observer.ProactiveCapabilityQueryPrompt(context.Background()) {
			return `{"queries":["private-guide"]}`
		}
		if err := revokeDispatchSkill(t.Context(), catalogue, grant); err != nil {
			t.Error(err)
		}
		return `{"skillIds":["private-guide"]}`
	})
	r.skills = catalogue
	r.store = &proactivePipelineStore{}
	work, packet := capabilityWork()
	var research *proactivitydata.CapabilityResearch
	if err := r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &research, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || research.Status != "complete" || len(research.Documents) != 0 || len(research.Unavailable) != 1 || research.Searches[0].Status != "found" {
		t.Fatal("denial turned into absence or body leaked", research)
	}
}
func TestCapabilityResearchUnavailableSearchSkipsReadChooser(t *testing.T) {
	catalogue, _ := skillFixture(t)
	calls := 0
	r := readerContextRuntime(t, func(system, body string) string {
		calls++
		if system != observer.ProactiveCapabilityQueryPrompt(context.Background()) {
			t.Error("unavailable skill offered to body chooser")
		}
		return `{"queries":["private-guide"]}`
	})
	r.skills = catalogue
	r.store = &proactivePipelineStore{}
	work, packet := capabilityWork()
	var research *proactivitydata.CapabilityResearch
	if err := r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &research, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || research.Searches[0].Entries[0].Status != "unavailable" || len(research.Documents) != 0 {
		t.Fatal("unavailable search mishandled")
	}
}
func TestCapabilityResearchRejectsInventedIDsAndUnboundedQueries(t *testing.T) {
	for _, tc := range []struct{ name, query, selection string }{{"too_many", `{"queries":["aa","bb","cc","dd"]}`, `{}`}, {"duplicate", `{"queries":["private-guide","private-guide"]}`, `{}`}, {"unknown", `{"queries":["private-guide"]}`, `{"skillIds":["invented"]}`}, {"duplicate_id", `{"queries":["private-guide"]}`, `{"skillIds":["private-guide","private-guide"]}`}} {
		t.Run(tc.name, func(t *testing.T) {
			catalogue, _ := skillFixture(t)
			grantDispatchSkill(t, catalogue)
			r := readerContextRuntime(t, func(system, body string) string {
				if system == observer.ProactiveCapabilityQueryPrompt(context.Background()) {
					return tc.query
				}
				return tc.selection
			})
			r.skills = catalogue
			r.store = &proactivePipelineStore{}
			work, packet := capabilityWork()
			var research *proactivitydata.CapabilityResearch
			if err := r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &research, func() error { return nil }); !errors.Is(err, recorderr.ErrInvalid) {
				t.Fatal("invalid model selection accepted", err)
			}
		})
	}
}
