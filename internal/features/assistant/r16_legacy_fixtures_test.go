package assistant

import (
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	ideaJob "github.com/dearsprout/sprout/internal/features/ideas/daily"

	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/features/ideas"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"reflect"
	"strings"
	"testing"
)

// Cross-round lifecycle tests run the current local research and
// content review stages with explicit controlled replies. Their callbacks count
// only the preparation/selection phases under test.
func legacyProactivityRuntime(t *testing.T, reply func(string, string) string) *Runtime {
	t.Helper()
	return readerContextRuntime(t, func(system, body string) string {
		switch system {
		case observer.ProactiveCapabilityQueryPrompt(context.Background()), observer.ProactiveLocalQueryPrompt(context.Background()):
			return `{"queries":[]}`
		case observer.ProactiveLocalUserPrompt(context.Background()), observer.ProactiveLocalGoalPrompt(context.Background()):
			return `{"findings":[]}`
		case ideaJob.ProactiveIdeaReviewPrompt(context.Background()):
			return legacyIdeaAssessmentResponse(t, body)
		}
		return reply(system, body)
	})
}

func legacyIdeaAssessmentResponse(t *testing.T, body string) string {
	t.Helper()
	var input struct {
		Contracts []ideas.ReviewContract `json:"contracts"`
	}
	if err := json.Unmarshal([]byte(body), &input); err != nil || len(input.Contracts) == 0 {
		t.Errorf("missing actual review contracts: %v", err)
		return `{}`
	}
	out := struct {
		Assessments []ideasdata.Assessment `json:"assessments"`
	}{Assessments: []ideasdata.Assessment{}}
	for _, contract := range input.Contracts {
		a := ideasdata.Assessment{Key: contract.Key, Digest: contract.Digest, Feasibility: 4, Personalization: 4, Novelty: 4, Value: 4, Craft: 4, Reason: "Synthetic lifecycle fixture: prepared local output matches its stated scope."}
		for _, item := range contract.Items {
			quote := item.Content
			if len(quote) > 1000 {
				quote = strings.Split(quote, "\n")[0]
				if len(quote) > 1000 {
					quote = string([]rune(quote)[:100])
				}
			}
			a.Bindings = append(a.Bindings, ideasdata.ReviewBinding{ItemID: item.ItemID, TargetDigest: item.Digest, Fulfilled: true, Quote: quote})
		}
		out.Assessments = append(out.Assessments, a)
	}
	return proactiveJSON(t, out)
}

func latestProactiveCheckpoint(t *testing.T, s *proactivePipelineStore) ideaJob.Checkpoint {
	t.Helper()
	if len(s.checkpoints) == 0 {
		t.Fatal("no durable checkpoint")
	}
	var cp ideaJob.Checkpoint
	if err := json.Unmarshal(s.checkpoints[len(s.checkpoints)-1], &cp); err != nil {
		t.Fatal(err)
	}
	return cp
}

func hasPreparedProactiveCheckpoint(t *testing.T, s *proactivePipelineStore) bool {
	t.Helper()
	for _, raw := range s.checkpoints {
		var cp ideaJob.Checkpoint
		if err := json.Unmarshal(raw, &cp); err != nil {
			t.Fatal(err)
		}
		if cp.Proposal != nil || cp.Selection != nil {
			return true
		}
	}
	return false
}

// Exercise the new audit through the whole runtime without the legacy helper:
// a missing or unrelated verdict cannot make a prepared card reach persistence.
func TestLegacyProactivityFullPipelineRequiresBoundReview(t *testing.T) {
	for _, mode := range []string{"valid", "missing", "wrong_build"} {
		t.Run(mode, func(t *testing.T) {
			packet, proposal, selection, work := proactivePipelineFixture()

			store := &proactivePipelineStore{packet: packet, paired: true}
			stages := []string{}
			r := readerContextRuntime(t, func(system, body string) string {
				switch {
				case system == observer.ProactiveLocalQueryPrompt(t.Context()) || system == observer.ProactiveCapabilityQueryPrompt(t.Context()):
					return `{"queries":[]}`
				case system == observer.ProactiveLocalUserPrompt(t.Context()) || system == observer.ProactiveLocalGoalPrompt(t.Context()):
					return `{"findings":[]}`
				case strings.HasPrefix(system, ideaJob.ProactiveIdeaPreparePrompt(t.Context())):
					stages = append(stages, "ideas")
					return proactiveJSON(t, proposal)
				case strings.HasPrefix(system, observer.ProactivePreparePrompt(context.Background())):
					stages = append(stages, "prepare")
					return proactiveJSON(t, proposal)
				case system == ideaJob.ProactiveIdeaReviewPrompt(context.Background()):
					stages = append(stages, "review")
					if mode == "missing" {
						return `{"assessments":[]}`
					}
					result := legacyIdeaAssessmentResponse(t, body)
					if mode == "wrong_build" {
						var out struct {
							Assessments []ideasdata.Assessment `json:"assessments"`
						}
						if err := json.Unmarshal([]byte(result), &out); err != nil {
							t.Error(err)
							return `{}`
						}
						out.Assessments[0].Digest = strings.Repeat("0", 64)
						return proactiveJSON(t, out)
					}
					return result
				case system == ideaJob.ProactiveDailySelectPrompt(context.Background()):
					stages = append(stages, "select")
					cp := latestProactiveCheckpoint(t, store)
					if cp.IdeaReview == nil || !cp.IdeaReview.Complete {
						t.Error("selector consumed ideas before durable independent review")
					}
					return proactiveJSON(t, selection)
				default:
					t.Error("unexpected model stage")
					return `{}`
				}
			})
			r.store = store
			err := runPair(t, r, store, work)
			if mode != "valid" {
				if err == nil || store.outputApplications != 0 || store.finishCalls != 0 || !reflect.DeepEqual(stages, []string{"prepare", "ideas", "review"}) {
					t.Fatalf("unbound review applied: err=%v stages=%v applications=%d", err, stages, store.outputApplications)
				}
				return
			}
			if err != nil || store.outputApplications != 1 || !reflect.DeepEqual(stages, []string{"prepare", "ideas", "review", "select"}) {
				t.Fatalf("full reviewed flow failed: err=%v stages=%v applications=%d", err, stages, store.outputApplications)
			}
			if len(store.finishedProposal.Ideas) != 1 || store.finishedProposal.Ideas[0].Review == nil {
				t.Fatal("published idea lost review")
			}
			work.Resume = fixtureResume(store.checkpoints[len(store.checkpoints)-1])
			if err = r.execute(t.Context(), work); err != nil || len(stages) != 4 || store.outputApplications != 1 {
				t.Fatalf("reviewed replay repeated model or persistence: err=%v stages=%v applications=%d", err, stages, store.outputApplications)
			}
		})
	}
}
