package assistant

import (
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	"github.com/dearsprout/sprout/internal/runtime/job"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"

	"context"
	"errors"

	"strings"
	"testing"
)

type resolvingPipelineStore struct {
	round13IndependentStore
	resolutions int
	resolved    proactivitydata.Packet
}

func (s *resolvingPipelineStore) ResolveProactiveSources(context.Context, workdata.Work, proactivitydata.Packet) (proactivitydata.Packet, error) {
	s.resolutions++
	return s.resolved, nil
}

func TestProactiveResolutionSavedBeforeAnyModel(t *testing.T) {
	for _, mode := range []string{"local", "no-evidence", "checkpoint-failed"} {
		t.Run(mode, func(t *testing.T) {
			p, w := round13IndependentPacket(t)
			resolved := p
			resolved.ConnectorSources = nil
			resolved.History, resolved.IdeaHistory = nil, nil
			resolved.ConnectorResolution = &proactivitydata.ConnectorResolution{Version: 1, Denied: 1}
			if mode == "no-evidence" {
				resolved.Messages, resolved.UserContext = nil, nil
			}
			s := &resolvingPipelineStore{round13IndependentStore: round13IndependentStore{proactivePipelineStore: proactivePipelineStore{packet: p}}, resolved: resolved}
			if mode == "checkpoint-failed" {
				s.checkpointErrorAt = 1
			}
			calls := 0
			r := readerContextRuntime(t, func(system, body string) string {
				calls++
				if len(s.checkpoints) == 0 || s.resolutions != 1 {
					t.Error("model ran before durable source decision")
				}
				for _, secret := range []string{"PRIVATE_CONNECTOR_MARKER", "PRIVATE_DRAFT_MARKER", "PRIVATE_IDEA_MARKER", "private-account"} {
					if strings.Contains(body, secret) {
						t.Errorf("unavailable data reached model: %s", secret)
					}
				}
				if (strings.HasPrefix(system, observer.ProactivePreparePrompt(context.Background())) || system == observer.ProactiveSelectPrompt(context.Background())) && !strings.Contains(body, "草稿已完成") {
					t.Error("independent local context lost")
				}
				if system == observer.ProactiveSelectPrompt(context.Background()) {
					return `{"reason":"No new useful outcome"}`
				}
				return `{}`
			})
			r.store = s
			err := r.execute(t.Context(), w)
			if mode == "checkpoint-failed" {
				if err == nil || calls != 0 {
					t.Fatal("failed checkpoint allowed model")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if mode == "no-evidence" {
				if calls != 0 || s.failure == "" || s.outputApplications != 0 {
					t.Fatal("unavailable-only packet presented as successful work")
				}
			} else if calls != 5 || s.failure != "" || s.outputApplications != 1 {
				t.Fatalf("local work blocked: calls=%d failure=%s applications=%d", calls, s.failure, s.outputApplications)
			}
		})
	}
}

func TestProactiveResumeNeverReplacesEvidence(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		p, w := round13IndependentPacket(t)
		cp := observer.ProactiveCheckpoint{Version: 1, Packet: p}
		if prepared {
			cp.Proposal = &proactivitydata.Proposal{}
		}
		w.Resume, _ = fixtureValue(cp)
		s := &resolvingPipelineStore{round13IndependentStore: round13IndependentStore{validateError: connectorcontract.ErrPermissionDenied}}
		r := readerContextRuntime(t, func(string, string) string { t.Error("resumed invalid evidence reached model"); return `{}` })
		r.store = s
		if err := r.execute(t.Context(), w); err != nil && !errors.Is(err, job.ErrLease) {
			t.Fatal(err)
		}
		if s.resolutions != 0 || s.failure == "" {
			t.Fatal("resume switched evidence instead of terminalizing")
		}
	}
}

func TestProactiveNoNewFactsNeverCallsModel(t *testing.T) {
	p, w := round13IndependentPacket(t)
	reduced := p
	reduced.ConnectorSources = nil
	reduced.ConnectorResolution = &proactivitydata.ConnectorResolution{Version: 1, Denied: 1, NoNewFacts: true}
	s := &resolvingPipelineStore{round13IndependentStore: round13IndependentStore{proactivePipelineStore: proactivePipelineStore{packet: p}}, resolved: reduced}
	r := readerContextRuntime(t, func(string, string) string { t.Error("already evaluated local facts reached model"); return `{}` })
	r.store = s
	if err := r.execute(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if s.resolutions != 1 || len(s.checkpoints) != 1 || s.failure != "" || s.outputApplications != 0 {
		t.Fatalf("nonquiet duplicate: %+v", s)
	}
	w.Resume = fixtureResume(s.checkpoints[0])
	if err := r.execute(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if s.resolutions != 1 || s.outputApplications != 0 {
		t.Fatal("duplicate resumed by changing evidence")
	}
}
