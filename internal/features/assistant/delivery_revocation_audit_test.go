package assistant

import (
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	ideaJob "github.com/dearsprout/sprout/internal/features/ideas/daily"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	"context"
	"encoding/json"
	"errors"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"

	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"testing"
)

// The repair checkpoint is a durable boundary. Permission may change after
// initial audit, including while a crashed worker waits to resume the repair.
func TestR16IndependentRevokedSkillCannotReachCopyRepair(t *testing.T) {
	catalog, _ := skillFixture(t)
	grant := grantDispatchSkill(t, catalog)
	packet, proposal, _, work := proactivePipelineFixture()
	repairCalls := 0
	r := readerContextRuntime(t, func(system, body string) string {
		switch system {
		case observer.ProactiveCapabilityQueryPrompt(context.Background()):
			return `{"queries":["private-guide"]}`
		case observer.ProactiveCapabilityReadPrompt(context.Background()):
			return `{"skillIds":["private-guide"]}`
		case ideaJob.ProactiveIdeaReviewPrompt(context.Background()):
			var answer struct {
				Assessments []ideasdata.Assessment `json:"assessments"`
			}
			if err := json.Unmarshal([]byte(ideaAuditAnswer(t, body, 4)), &answer); err != nil {
				t.Error(err)
			}
			for i := range answer.Assessments {
				answer.Assessments[i].Craft = 2
			}
			raw, _ := json.Marshal(answer)
			return string(raw)
		case ideaJob.ProactiveIdeaRepairPrompt(context.Background()):
			repairCalls++
			return `{"cards":[]}`
		}
		t.Errorf("unexpected stage: %s", system)
		return `{}`
	})
	r.skills = catalog
	r.store = &proactivePipelineStore{}
	var research *proactivitydata.CapabilityResearch
	if err := r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &research, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	packet.CapabilityResearch = research
	r.store = &proactivePipelineStore{}
	cp := ideaJob.Checkpoint{ProactiveCheckpoint: observer.ProactiveCheckpoint{Version: observer.CheckpointVersion, Packet: packet, Proposal: &proposal}}
	revoked := false
	err := ideaJob.New(r.Observer()).ReviewProactiveIdeas(t.Context(), work, &cp, func() error {
		if cp.IdeaReview != nil && cp.IdeaReview.RepairAttempted && !revoked {
			revoked = true
			return revokeDispatchSkill(t.Context(), catalog, grant)
		}
		return nil
	})
	if !revoked {
		t.Fatal("fixture did not cross the saved repair boundary")
	}
	if repairCalls != 0 {
		t.Errorf("revoked skill-derived proposal reached copy repair model %d time(s)", repairCalls)
	}
	if !errors.Is(err, skills.ErrUnavailable) {
		t.Errorf("revocation did not terminate audit: %v", err)
	}
}

func TestR16IndependentAuditCannotSwapOrOmitActualOutputs(t *testing.T) {
	for _, mode := range []string{"missing", "swapped", "invented_quote", "duplicate_binding", "semantic_duplicate"} {
		t.Run(mode, func(t *testing.T) {
			packet, proposal, _, work := proactivePipelineFixture()
			proposal.Ideas = proposal.Ideas[:1]
			p := &proposal.Ideas[0]
			p.Detail.Items = append(p.Detail.Items, ideasdata.Item{ID: "checklist", Title: "检查清单", Summary: "检查选择条件。", Selectable: true})
			p.Sections["checklist"] = "- [ ] 检查可用时间\n- [ ] 核对预算"
			packet.IdeaHistory = []proactivitydata.IdeaHistory{{Key: "already-activated"}}
			r := readerContextRuntime(t, func(system, body string) string {
				if system != ideaJob.ProactiveIdeaReviewPrompt(context.Background()) {
					t.Errorf("unexpected repair of invalid review")
				}
				var answer struct {
					Assessments []ideasdata.Assessment `json:"assessments"`
				}
				if err := json.Unmarshal([]byte(ideaAuditAnswer(t, body, 4)), &answer); err != nil {
					t.Error(err)
				}
				a := &answer.Assessments[0]
				switch mode {
				case "missing":
					a.Bindings = a.Bindings[:1]
				case "swapped":
					a.Bindings[0].TargetDigest, a.Bindings[1].TargetDigest = a.Bindings[1].TargetDigest, a.Bindings[0].TargetDigest
				case "invented_quote":
					a.Bindings[0].Quote = "This text never appeared in either actual output."
				case "duplicate_binding":
					a.Bindings[1] = a.Bindings[0]
				case "semantic_duplicate":
					a.DuplicateOf = "already-activated"
					a.Novelty = 5
				}
				raw, _ := json.Marshal(answer)
				return string(raw)
			})
			r.store = &proactivePipelineStore{}
			cp := ideaJob.Checkpoint{ProactiveCheckpoint: observer.ProactiveCheckpoint{Version: observer.CheckpointVersion, Packet: packet, Proposal: &proposal}}
			err := ideaJob.New(r.Observer()).ReviewProactiveIdeas(t.Context(), work, &cp, func() error { return nil })
			if mode == "semantic_duplicate" {
				if err != nil || len(cp.Proposal.Ideas) != 0 {
					t.Fatalf("positive scores bypassed duplicate judgment: err=%v remaining=%d", err, len(cp.Proposal.Ideas))
				}
			} else if err == nil {
				t.Fatal("invalid independent output binding accepted")
			}
		})
	}
}

func TestR16IndependentRevocationBetweenDeliveryModelsStopsSecondReader(t *testing.T) {
	catalog, _ := skillFixture(t)
	grant := grantDispatchSkill(t, catalog)
	packet, _, _, work := proactivePipelineFixture()
	writerCalls, readerCalls := 0, 0
	r := readerContextRuntime(t, func(system, body string) string {
		switch system {
		case observer.ProactiveCapabilityQueryPrompt(context.Background()):
			return `{"queries":["private-guide"]}`
		case observer.ProactiveCapabilityReadPrompt(context.Background()):
			return `{"skillIds":["private-guide"]}`
		case observer.ProactiveDeliveryPrompt(context.Background()):
			writerCalls++
			if err := revokeDispatchSkill(t.Context(), catalog, grant); err != nil {
				t.Error(err)
			}
			return `{"send":true,"text":"The comparison is ready."}`
		case observer.ProactiveDeliveryReviewPrompt(context.Background()):
			readerCalls++
			return `{"approved":true}`
		}
		t.Errorf("unexpected stage")
		return `{}`
	})
	r.skills = catalog
	r.store = &proactivePipelineStore{}
	var research *proactivitydata.CapabilityResearch
	if err := r.Observer().PrepareProactiveCapabilities(t.Context(), work, packet, &research, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	outcome, err := r.Observer().ReviewProactiveDelivery(t.Context(), proactivitydata.DeliveryPacket{WorkID: work.ID, SessionID: work.SessionID, Model: work.Model, Draft: "The comparison is ready.", Context: packet, CapabilityResearch: research})
	if !errors.Is(err, skills.ErrUnavailable) || outcome.Send || writerCalls != 1 || readerCalls != 0 {
		t.Fatalf("revocation crossed independent read: err=%v send=%v writer=%d reader=%d", err, outcome.Send, writerCalls, readerCalls)
	}
}
