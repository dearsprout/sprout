package daily

import (
	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"time"

	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const maintenanceBatchSize = 3
const IdeaMaintenanceInputLimit = 256000

type ideaMaintenanceStoreV2 interface {
	LoadIdeaMaintenanceV2(context.Context, workdata.Work, proactivitydata.Packet, []proactivitydata.IdeaRetirement) (proactivitydata.IdeaMaintenanceAdmission, error)
	CheckIdeaMaintenanceV2(context.Context, workdata.Work, proactivitydata.Packet, []proactivitydata.IdeaMaintenanceCandidate, []proactivitydata.IdeaMaintenanceExclusion, []proactivitydata.IdeaRetirement, string) (proactivitydata.IdeaMaintenanceAdmission, error)
}
type IdeaMaintenanceObservation struct {
	DecisionIDs       []string        `json:"decisionIds,omitempty"`
	ReviewIDs         []string        `json:"reviewIds,omitempty"`
	ReviewInput       json.RawMessage `json:"reviewInput,omitempty"`
	ReviewInputDigest string          `json:"reviewInputDigest,omitempty"`

	DecisionText  string                  `json:"decisionText,omitempty"`
	ReviewText    string                  `json:"reviewText,omitempty"`
	DecisionCalls *observer.ObservedCalls `json:"decisionCalls,omitempty"`
	ReviewCalls   *observer.ObservedCalls `json:"reviewCalls,omitempty"`
	Input         json.RawMessage         `json:"input"`
	InputDigest   string                  `json:"inputDigest"`
	InputBytes    int                     `json:"inputBytes"`
	InputLimit    int                     `json:"inputLimit"`
	Decisions     json.RawMessage         `json:"decisions,omitempty"`
	Reviews       json.RawMessage         `json:"reviews,omitempty"`
	DecisionDone  bool                    `json:"decisionDone"`
	ReviewDone    bool                    `json:"reviewDone"`
	Failure       string                  `json:"failure,omitempty"`
}
type ProactiveIdeaMaintenanceCheckpoint struct {
	Exclusions []proactivitydata.IdeaMaintenanceExclusion `json:"exclusions,omitempty"`
	Version    int                                        `json:"version"`
	Candidates []proactivitydata.IdeaMaintenanceCandidate `json:"candidates"`

	Retirements []proactivitydata.IdeaRetirement        `json:"retirements"`
	Batches     []IdeaMaintenanceObservation            `json:"batches"`
	Cursor      int                                     `json:"cursor"`
	Results     []proactivitydata.IdeaMaintenanceResult `json:"results"`
	Done        bool                                    `json:"done"`
}
type MaintenanceProjection struct {
	AuthoredAt     time.Time        `json:"authoredAt"`
	IdeaID         string           `json:"ideaId"`
	ContractDigest string           `json:"contractDigest"`
	Detail         ideasdata.Detail `json:"detail"`
	BuildKind      string           `json:"buildKind"`
	BuildDigest    string           `json:"buildDigest"`
	ChangedGoals   []goalsdata.Goal `json:"changedGoals"`
}

func IdeaMaintenancePrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/idea-maintenance")
}

func IdeaMaintenanceReviewPrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/idea-maintenance-review")
}

func (r *Service) PrepareProactiveIdeaMaintenance(ctx context.Context, w workdata.Work, p *proactivitydata.Packet, proposal *proactivitydata.Proposal, selection *proactivitydata.Selection, checkpoint **ProactiveIdeaMaintenanceCheckpoint, save func() error) error {
	storeV2, ok := r.Store.(ideaMaintenanceStoreV2)
	if !ok {
		return recorderr.ErrInvalid
	}
	if proposal == nil || selection == nil {
		return recorderr.ErrInvalid
	}
	selected := *proposal
	if err := selected.FilterOutputs(*selection); err != nil {
		return err
	}
	cp := *checkpoint
	if cp == nil {
		var candidates []proactivitydata.IdeaMaintenanceCandidate
		var exclusions []proactivitydata.IdeaMaintenanceExclusion
		var err error
		var admission proactivitydata.IdeaMaintenanceAdmission
		admission, err = storeV2.LoadIdeaMaintenanceV2(ctx, w, *p, selected.RetireIdeas)
		candidates, exclusions = admission.Candidates, admission.Exclusions
		if err != nil {
			return err
		}
		cp = &ProactiveIdeaMaintenanceCheckpoint{Version: 2, Exclusions: exclusions, Candidates: candidates, Retirements: selected.RetireIdeas}
		*checkpoint = cp
		if err = save(); err != nil {
			return err
		}
	}
	if cp.Version != 2 || proactivitydata.Digest(cp.Retirements) != proactivitydata.Digest(selected.RetireIdeas) || len(cp.Candidates) > proactivitydata.IdeaMaintenanceLimit || cp.Cursor < 0 || cp.Cursor > len(cp.Candidates) || !cp.ValidShape() {
		return recorderr.ErrInvalid
	}
	check := func(stage string) error {
		admission, err := storeV2.CheckIdeaMaintenanceV2(ctx, w, *p, cp.Candidates, cp.Exclusions, cp.Retirements, stage)
		if err != nil {
			return err
		}
		if proactivitydata.Digest(admission.Candidates) != proactivitydata.Digest(cp.Candidates) || !proactivitydata.MaintenanceExclusionsValid(cp.Candidates, admission.Exclusions) {
			return recorderr.ErrInvalid
		}
		for _, prior := range cp.Exclusions {
			found := false
			for _, current := range admission.Exclusions {
				found = found || proactivitydata.Digest(prior) == proactivitydata.Digest(current)
			}
			if !found {
				return recorderr.ErrInvalid
			}
		}
		if proactivitydata.Digest(admission.Exclusions) != proactivitydata.Digest(cp.Exclusions) {
			cp.Exclusions = admission.Exclusions
			return save()
		}
		return nil
	}
	if err := check("restore"); err != nil {
		return err
	}
	for !cp.Done && cp.Cursor < len(cp.Candidates) {
		end := min(cp.Cursor+maintenanceBatchSize, len(cp.Candidates))
		batch := cp.Candidates[cp.Cursor:end]
		index := cp.Cursor / maintenanceBatchSize
		if len(cp.Batches) == index {
			input, ids := maintenanceInput(*p, batch, cp.Exclusions)
			observation := IdeaMaintenanceObservation{DecisionIDs: ids, InputDigest: proactivitydata.Digest([]byte(input)), InputBytes: len(input), InputLimit: IdeaMaintenanceInputLimit}
			if len(input) > IdeaMaintenanceInputLimit {
				observation.Failure = "input_limit_no_truncation"
				observation.DecisionDone = true
				observation.ReviewDone = true
			} else {
				observation.Input = input
			}
			cp.Batches = append(cp.Batches, observation)
			if err := save(); err != nil {
				return err
			}
		}
		if len(cp.Batches) != index+1 {
			return recorderr.ErrInvalid
		}
		b := &cp.Batches[index]
		if !b.DecisionDone {
			if err := check("decision"); err != nil {
				return err
			}
			{
				input, ids := maintenanceInput(*p, batch, cp.Exclusions)
				b.Input = input
				b.InputBytes = len(input)
				b.InputDigest = proactivitydata.Digest([]byte(input))
				b.DecisionIDs = ids
				if len(input) > IdeaMaintenanceInputLimit {
					b.Input = nil
					b.Failure = "input_limit_no_truncation"
					b.DecisionDone = true
					b.ReviewDone = true
				} else if len(ids) == 0 {
					b.DecisionDone = true
					b.ReviewDone = true
				}
				if err := save(); err != nil {
					return err
				}
			}
			var raw json.RawMessage
			var rawText, failure string
			var calls *observer.ObservedCalls
			var err error
			if !b.DecisionDone {
				raw, rawText, failure, calls, err = r.ObserveJSON(r.Stage(ctx, "idea-maintenance"), w.Model, IdeaMaintenancePrompt(ctx), b.Input)
			} else {
				failure = b.Failure
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return err
			}
			if calls != nil {
				failure = "unexpected_tool_calls"
			}
			b.DecisionText = rawText
			b.DecisionCalls = calls
			b.Decisions = raw
			b.Failure = failure
			b.DecisionDone = true
			if err = save(); err != nil {
				return err
			}
		}
		if !b.ReviewDone {
			if err := check("review"); err != nil {
				return err
			}
			// Do not reroll malformed decisions. An independent bounded observation can
			// only audit the original observation; it cannot rewrite it.
			var encoded []byte
			{
				input, ids := maintenanceInput(*p, batch, cp.Exclusions)
				var original struct {
					Decisions []proactivitydata.IdeaMaintenanceDecision `json:"decisions"`
				}
				_ = json.Unmarshal(b.Decisions, &original)
				kept := []proactivitydata.IdeaMaintenanceDecision{}
				for _, d := range original.Decisions {
					if maintenanceHasID(ids, d.IdeaID) && maintenanceHasID(b.DecisionIDs, d.IdeaID) {
						kept = append(kept, d)
					}
				}
				b.ReviewIDs = ids
				encoded, _ = json.Marshal(struct {
					Input     json.RawMessage `json:"input"`
					Decisions any             `json:"decisions"`
				}{input, struct {
					Decisions []proactivitydata.IdeaMaintenanceDecision `json:"decisions"`
				}{kept}})
				b.ReviewInput = encoded
				if len(encoded) > IdeaMaintenanceInputLimit+96000 {
					b.ReviewInput = nil
				}
				b.ReviewInputDigest = proactivitydata.Digest([]byte(encoded))
				if err := save(); err != nil {
					return err
				}
			}
			input := json.RawMessage(encoded)
			if len(encoded) > IdeaMaintenanceInputLimit+96000 {
				b.Failure = "review_input_limit"
			} else if len(b.Decisions) > 0 && b.Failure == "" && len(b.ReviewIDs) > 0 {
				raw, rawText, failure, calls, err := r.ObserveJSON(r.Stage(ctx, "idea-maintenance-review"), w.Model, IdeaMaintenanceReviewPrompt(ctx), input)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err != nil {
					return err
				}
				if calls != nil {
					failure = "unexpected_tool_calls"
				}
				b.ReviewText = rawText
				b.ReviewCalls = calls
				b.Reviews = raw
				if failure != "" {
					b.Failure = failure
				}
			}
			b.ReviewDone = true
			if err := save(); err != nil {
				return err
			}
		}
		if b.Failure == "" {
			var decisions struct {
				Decisions []proactivitydata.IdeaMaintenanceDecision `json:"decisions"`
			}
			var reviews struct {
				Reviews []proactivitydata.IdeaMaintenanceReview `json:"reviews"`
			}
			if json.Unmarshal(b.Decisions, &decisions) == nil && json.Unmarshal(b.Reviews, &reviews) == nil && len(decisions.Decisions) <= 3 && len(reviews.Reviews) <= 3 {
				for _, c := range batch {
					if proactivitydata.MaintenanceExcluded(cp.Exclusions, c.IdeaID) || !maintenanceHasID(b.DecisionIDs, c.IdeaID) || !maintenanceHasID(b.ReviewIDs, c.IdeaID) {
						continue
					}
					ds, rs := 0, 0
					var d proactivitydata.IdeaMaintenanceDecision
					var review proactivitydata.IdeaMaintenanceReview
					for _, v := range decisions.Decisions {
						if v.IdeaID == c.IdeaID {
							ds++
							d = v
						}
					}
					for _, v := range reviews.Reviews {
						if v.IdeaID == c.IdeaID {
							rs++
							review = v
						}
					}
					if ds == 1 && rs == 1 && c.ValidateDecision(*p, d) && proactivitydata.Text(review.Reason, 1600) {
						cp.Results = append(cp.Results, proactivitydata.IdeaMaintenanceResult{Decision: d, Review: review})
					}
				}
			}
		}
		cp.Cursor = end
		if err := save(); err != nil {
			return err
		}
	}
	if err := check("complete"); err != nil {
		return err
	}
	p.IdeaMaintenance = &proactivitydata.IdeaMaintenanceBatch{Version: cp.Version, Exclusions: cp.Exclusions, Candidates: cp.Candidates, Results: cp.Results, Retirements: cp.Retirements}
	cp.Done = true
	return save()
}
