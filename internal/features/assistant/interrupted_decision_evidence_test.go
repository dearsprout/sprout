package assistant

import (
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"

	"context"
	"encoding/json"

	"strings"
	"testing"
)

type round14IndependentStore struct {
	round13IndependentStore
	resolutions int
	reduced     proactivitydata.Packet
}

func (s *round14IndependentStore) ResolveProactiveSources(_ context.Context, _ workdata.Work, p proactivitydata.Packet) (proactivitydata.Packet, error) {
	s.resolutions++
	if p.ConnectorResolution != nil {
		return p, nil
	}
	// Model the store's separate durable source decision, surviving a failure
	// while writing the runtime checkpoint immediately afterwards.
	s.packet = s.reduced
	return s.packet, nil
}
func TestRound14IndependentInterruptedDecisionAndModelStages(t *testing.T) {
	for _, stop := range []string{"resolution", "prepared", "selected"} {
		t.Run(stop, func(t *testing.T) {
			p, w := round13IndependentPacket(t)
			reduced := p
			reduced.ConnectorSources = nil
			reduced.History = nil
			reduced.IdeaHistory = nil
			reduced.ConnectorResolution = &proactivitydata.ConnectorResolution{Version: 1, Unavailable: 1}
			s := &round14IndependentStore{round13IndependentStore: round13IndependentStore{proactivePipelineStore: proactivePipelineStore{packet: p}}, reduced: reduced}
			switch stop {
			case "resolution":
				s.checkpointErrorAt = 1
			case "prepared":
				s.checkpointErrorWhen = func(cp observer.ProactiveCheckpoint) bool { return cp.Selection != nil }
			case "selected":
				s.finishSourceError = connectorcontract.ErrUnavailable
			}
			prepares, selects := 0, 0
			r := legacyProactivityRuntime(t, func(system, body string) string {
				if len(s.checkpoints) == 0 {
					t.Error("model consumed decision before checkpoint")
				}
				var cp observer.ProactiveCheckpoint
				if json.Unmarshal(s.checkpoints[0], &cp) != nil || !sameCheckpointJSON(cp.Packet, reduced) {
					t.Error("first checkpoint did not contain exact reduced packet")
				}
				if strings.Contains(body, "PRIVATE_") || strings.Contains(body, "private-account") {
					t.Error("discarded source/history leaked into model")
				}
				if !strings.Contains(body, "草稿已完成") {
					t.Error("local evidence lost")
				}
				if system == observer.ProactiveSelectPrompt(context.Background()) {
					selects++
					return `{"reason":"No new outcome"}`
				}
				prepares++
				return `{}`
			})
			r.store = s
			if err := r.execute(t.Context(), w); err == nil {
				t.Fatal("injected interruption was not returned")
			}
			if s.outputApplications != 0 {
				t.Fatal("interrupted work applied output")
			}
			if len(s.checkpoints) > 0 {
				w.Resume = fixtureResume(append(json.RawMessage(nil), s.checkpoints[len(s.checkpoints)-1]...))
			}
			s.checkpointErrorAt = 0
			s.checkpointErrorWhen = nil
			s.finishSourceError = nil
			if err := r.execute(t.Context(), w); err != nil {
				t.Fatal(err)
			}
			expectedSelects := 1
			if stop == "prepared" {
				expectedSelects = 2
			}
			if prepares != 1 || selects != expectedSelects || s.outputApplications != 1 || s.failure != "" {
				t.Fatalf("wrong recovery prepare=%d select=%d output=%d failure=%s", prepares, selects, s.outputApplications, s.failure)
			}
			wantResolutions := 1
			if stop == "resolution" {
				wantResolutions = 2
			}
			if s.resolutions != wantResolutions {
				t.Fatalf("checkpoint resume reran source resolution: %d", s.resolutions)
			}
			w.Resume = fixtureResume(append(json.RawMessage(nil), s.checkpoints[len(s.checkpoints)-1]...))
			if err := r.execute(t.Context(), w); err != nil {
				t.Fatal(err)
			}
			if prepares != 1 || selects != expectedSelects || s.outputApplications != 1 {
				t.Fatal("completed checkpoint replay repeated model or output")
			}
		})
	}
}

func TestRound14IndependentNoEvidenceCannotSucceed(t *testing.T) {
	for _, mode := range []string{"nothing", "assistant_only", "identity_only", "memory"} {
		t.Run(mode, func(t *testing.T) {
			p, w := round13IndependentPacket(t)
			reduced := p
			reduced.Messages = nil
			reduced.History = nil
			reduced.IdeaHistory = nil
			reduced.ConnectorSources = nil
			reduced.UserContext = nil
			reduced.ConnectorResolution = &proactivitydata.ConnectorResolution{Version: 1, Denied: 1}
			switch mode {
			case "assistant_only":
				reduced.Messages = []proactivitydata.Message{{ID: "assistant", Role: "assistant", Text: "Earlier automated output"}}
			case "identity_only":
				reduced.UserContext = &proactivitydata.UserContext{Version: "synthetic", Identity: "Friendly assistant", Memory: " \n\t"}
			case "memory":
				reduced.UserContext = &proactivitydata.UserContext{Version: "synthetic", Memory: "I prefer editable local notes."}
			}
			s := &round14IndependentStore{round13IndependentStore: round13IndependentStore{proactivePipelineStore: proactivePipelineStore{packet: p}}, reduced: reduced}
			calls := 0
			r := legacyProactivityRuntime(t, func(system, _ string) string {
				calls++
				if system == observer.ProactiveSelectPrompt(context.Background()) {
					return `{"reason":"No new useful outcome"}`
				}
				return `{}`
			})
			r.store = s
			if err := r.execute(t.Context(), w); err != nil {
				t.Fatal(err)
			}
			if mode == "memory" {
				if calls != 2 || s.outputApplications != 1 || s.failure != "" {
					t.Fatalf("memory-only local continuation failed: %d %s", calls, s.failure)
				}
				return
			}
			if calls != 0 || s.outputApplications != 0 || !strings.Contains(s.failure, "no independent local evidence") {
				t.Fatalf("no evidence reported success: calls=%d failure=%s", calls, s.failure)
			}
		})
	}
}
