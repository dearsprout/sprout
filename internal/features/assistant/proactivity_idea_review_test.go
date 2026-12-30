package assistant

import (
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	ideaJob "github.com/dearsprout/sprout/internal/features/ideas/daily"

	"context"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/features/ideas"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"testing"
)

func ideaAuditAnswer(t *testing.T, body string, score int) string {
	t.Helper()
	var input struct {
		Contracts []ideas.ReviewContract `json:"contracts"`
	}
	if err := json.Unmarshal([]byte(body), &input); err != nil {
		t.Fatal(err)
	}
	result := []ideasdata.Assessment{}
	for _, c := range input.Contracts {
		a := ideasdata.Assessment{Key: c.Key, Digest: c.Digest, Feasibility: score, Personalization: 4, Novelty: 4, Value: 4, Craft: 4, Reason: "Read the actual fixture deliverable"}
		for _, target := range c.Items {
			a.Bindings = append(a.Bindings, ideasdata.ReviewBinding{ItemID: target.ItemID, TargetDigest: target.Digest, Fulfilled: score >= 3, Quote: target.Content})
		}
		result = append(result, a)
	}
	return proactiveJSON(t, map[string]any{"assessments": result})
}

func TestIdeaIndependentAuditRejectsOverpromiseAndResumesWithoutRejudging(t *testing.T) {
	for _, score := range []int{1, 4} {
		t.Run(string(rune('0'+score)), func(t *testing.T) {
			packet, proposal, _, work := proactivePipelineFixture()
			calls := 0
			r := readerContextRuntime(t, func(system, body string) string {
				calls++
				if system != ideaJob.ProactiveIdeaReviewPrompt(context.Background()) {
					t.Fatal("unexpected audit stage")
				}
				return ideaAuditAnswer(t, body, score)
			})
			r.store = &proactivePipelineStore{}
			cp := ideaJob.Checkpoint{ProactiveCheckpoint: observer.ProactiveCheckpoint{Version: observer.CheckpointVersion, Packet: packet, Proposal: &proposal}}
			var saved []byte
			save := func() error { var err error; saved, err = json.Marshal(cp); return err }
			if err := ideaJob.New(r.Observer()).ReviewProactiveIdeas(t.Context(), work, &cp, save); err != nil {
				t.Fatal(err)
			}
			if score < 3 && len(cp.Proposal.Ideas) != 0 {
				t.Fatal("unsupported promises retained")
			}
			if score >= 3 {
				for _, p := range cp.Proposal.Ideas {
					if err := ideas.CheckReview(t.Context(), p); err != nil {
						t.Fatal(err)
					}
				}
			}
			var resumed ideaJob.Checkpoint
			if err := json.Unmarshal(saved, &resumed); err != nil {
				t.Fatal(err)
			}
			if err := ideaJob.New(r.Observer()).ReviewProactiveIdeas(t.Context(), work, &resumed, func() error { return errors.New("completed audit should not rewrite") }); err != nil {
				t.Fatal(err)
			}
			if calls != 1 {
				t.Fatal("completed independent review repeated")
			}
		})
	}
}

func TestIdeaAuditMalformedResponseCannotBecomeCompletion(t *testing.T) {
	packet, proposal, _, work := proactivePipelineFixture()
	r := readerContextRuntime(t, func(string, string) string { return `{"assessments":[]}` })
	r.store = &proactivePipelineStore{}
	cp := ideaJob.Checkpoint{ProactiveCheckpoint: observer.ProactiveCheckpoint{Packet: packet, Proposal: &proposal}}
	if err := ideaJob.New(r.Observer()).ReviewProactiveIdeas(t.Context(), work, &cp, func() error { return nil }); err == nil || cp.IdeaReview != nil {
		t.Fatal("missing assessments accepted")
	}
}
