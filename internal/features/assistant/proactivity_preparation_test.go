package assistant

import (
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"context"
	"encoding/json"
	"errors"
	inference "github.com/dearsprout/sprout/internal/adapters/model"

	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPreparationGroupsRemainIndependentAndOldGoalsIgnored(t *testing.T) {
	p, proposal, _, _ := proactivePipelineFixture()
	proposal.Ideas = nil
	for _, raw := range []string{proactiveJSON(t, proposal), `{"opportunities":` + proactiveJSON(t, proposal.Opportunities) + `,"goals":true}`} {
		out, bad := observer.FilterProactivePreparation(p, json.RawMessage(raw))
		if len(out.Opportunities) != 2 || len(bad) != 0 || p.Validate(out) != nil {
			t.Fatal("preparation admitted old goals or lost grounded opportunities", out, bad)
		}
	}
	proposal.Opportunities = append(proposal.Opportunities, proposal.Opportunities[0])
	out, bad := observer.FilterProactivePreparation(p, json.RawMessage(proactiveJSON(t, proposal)))
	if len(out.Opportunities) != 1 || out.Opportunities[0].Key != "less-useful" || len(bad) != 2 {
		t.Fatal("duplicate group isolation failed", out, bad)
	}
}
func TestPreparationCurrentCheckpointNeverRerolls(t *testing.T) {
	for _, stage := range []string{"preparation", "complete"} {
		t.Run(stage, func(t *testing.T) {
			p, proposal, _, w := proactivePipelineFixture()
			proposal.Ideas = nil
			s := &proactivePipelineStore{packet: p}
			calls := map[string]int{}
			r := readerContextRuntime(t, func(system, _ string) string {
				if strings.HasPrefix(system, observer.ProactivePreparePrompt(context.Background())) {
					calls["prepare"]++
					return proactiveJSON(t, proposal)
				}
				t.Fatal("unexpected stage")
				return "{}"
			})
			r.store = s
			cp := observer.ProactiveCheckpoint{Version: observer.CheckpointVersion, Packet: p}
			var durable []byte
			interrupted := false
			save := func() error {
				durable, _ = json.Marshal(cp)
				current := "preparation"
				if cp.Proposal != nil {
					current = "complete"
				}
				if current == stage && !interrupted {
					interrupted = true
					return errors.New("after durable write")
				}
				return nil
			}
			if err := r.Observer().PrepareProactiveOutputs(t.Context(), w, &cp, save); err == nil {
				t.Fatal("missing interruption")
			}
			if err := json.Unmarshal(durable, &cp); err != nil {
				t.Fatal(err)
			}
			if cp.Proposal == nil {
				if err := r.Observer().PrepareProactiveOutputs(t.Context(), w, &cp, save); err != nil {
					t.Fatal(err)
				}
			}
			if calls["prepare"] != 1 || len(cp.Proposal.Opportunities) != 2 {
				t.Fatal(calls, cp.Proposal)
			}
		})
	}
}
func TestPreparationRejectsChangedEvidenceBeforeAnotherModel(t *testing.T) {
	p, proposal, _, w := proactivePipelineFixture()
	s := &preparationStore{proactivePipelineStore: proactivePipelineStore{packet: p}}
	calls := 0
	r := readerContextRuntime(t, func(string, string) string { calls++; return proactiveJSON(t, proposal) })
	r.store = s
	cp := observer.ProactiveCheckpoint{Version: observer.CheckpointVersion, Packet: p}
	err := r.Observer().PrepareProactiveOutputs(t.Context(), w, &cp, func() error { s.stale = true; return nil })
	if !errors.Is(err, recorderr.ErrConflict) || calls != 1 || cp.Proposal != nil {
		t.Fatal(err, calls)
	}
}

type preparationStore struct {
	proactivePipelineStore
	stale bool
}

func (s *preparationStore) ValidateProactiveSources(context.Context, workdata.Work, proactivitydata.Packet) error {
	if s.stale {
		return recorderr.ErrConflict
	}
	return nil
}
func TestPreparationUnexpectedCallsAreObservedNeverExecuted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "content": "not allowed", "tool_calls": []any{map[string]any{
				"id": "synthetic-call", "type": "function", "function": map[string]any{"name": "unexpected_action", "arguments": `{"value":"synthetic"}`},
			}}},
		}}})
	}))
	defer server.Close()
	r := newTestRuntime(&workStore{}, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil)
	raw, text, failure, calls, err := r.Observer().ObserveJSON(t.Context(), "fixture", "observe", struct{}{})
	if err != nil || string(raw) != "null" || text != "not allowed" || failure != "unexpected_tool_calls" || calls == nil || calls.Count != 1 || !strings.Contains(string(calls.Raw), "synthetic-call") || calls.Digest != proactivitydata.Digest(string(calls.Raw)) {
		t.Fatalf("lost rejected observation: failure=%s err=%v", failure, err)
	}
}
func TestPreparationOversizedTextHasExplicitDigestBoundary(t *testing.T) {
	value := strings.Repeat("x", 96001)
	r := readerContextRuntime(t, func(_, _ string) string { return value })
	raw, text, failure, calls, err := r.Observer().ObserveJSON(t.Context(), "fixture", "observe", struct{}{})
	if err != nil || string(raw) != "null" || failure != "response_limit" || calls != nil || text != "oversized response digest: "+proactivitydata.Digest(value) {
		t.Fatal("oversized raw observation was accepted or boundary lost", err)
	}
}
