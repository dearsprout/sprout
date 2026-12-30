package daily

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func ProactiveIdeaReviewPrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/idea-review")
}

func ProactiveIdeaRepairPrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/idea-repair")
}

type ideaReviewCheckpoint struct {
	Version           int                    `json:"version"`
	Complete          bool                   `json:"complete"`
	Initial           []ideasdata.Assessment `json:"initial"`
	RepairAttempted   bool                   `json:"repairAttempted"`
	RepairCandidates  []ideasdata.Proposal   `json:"repairCandidates,omitempty"`
	RepairAssessments []ideasdata.Assessment `json:"repairAssessments,omitempty"`
	RepairFailure     string                 `json:"repairFailure,omitempty"`
}

func (r *Service) assessProactiveIdeas(ctx context.Context, work workdata.Work, packet proactivitydata.Packet, proposals []ideasdata.Proposal) ([]ideasdata.Assessment, error) {
	if err := r.ValidateEvidence(ctx, work, packet); err != nil {
		return nil, err
	}
	contracts := make([]ideas.ReviewContract, 0, len(proposals))
	for _, p := range proposals {
		c, err := ideas.CompileReview(ctx, p)
		if err != nil {
			return nil, err
		}
		contracts = append(contracts, c)
	}
	var output struct {
		Assessments []ideasdata.Assessment `json:"assessments"`
	}
	input := struct {
		Packet    any                    `json:"packet"`
		Contracts []ideas.ReviewContract `json:"contracts"`
	}{r.ModelInput(ctx, packet, nil), contracts}
	if err := r.GenerateJSON(r.Stage(ctx, "idea-review"), work.Model, ProactiveIdeaReviewPrompt(ctx), input, &output); err != nil {
		return nil, err
	}
	if err := r.ValidateEvidence(ctx, work, packet); err != nil {
		return nil, err
	}
	if len(output.Assessments) != len(contracts) {
		return nil, recorderr.ErrInvalid
	}
	seen := map[string]bool{}
	for _, a := range output.Assessments {
		var c *ideas.ReviewContract
		for i := range contracts {
			if contracts[i].Key == a.Key {
				c = &contracts[i]
			}
		}
		if c == nil || seen[a.Key] {
			return nil, recorderr.ErrInvalid
		}
		seen[a.Key] = true
		if err := c.Validate(a); err != nil {
			return nil, err
		}
		if a.DuplicateOf != "" {
			found := false
			for _, h := range packet.IdeaHistory {
				found = found || h.Key == a.DuplicateOf
			}
			if !found {
				return nil, recorderr.ErrInvalid
			}
		}
	}
	return output.Assessments, nil
}

func (r *Service) repairProactiveIdeaCopy(ctx context.Context, work workdata.Work, packet proactivitydata.Packet, proposals []ideasdata.Proposal, reviews []ideasdata.Assessment) ([]ideasdata.Proposal, error) {
	if err := r.ValidateEvidence(ctx, work, packet); err != nil {
		return nil, err
	}
	type copyCard struct {
		Key, Title, Summary string
		PreviewTitle        string            `json:"previewTitle"`
		PreviewDescription  string            `json:"previewDescription"`
		ItemTitles          map[string]string `json:"itemTitles"`
		ItemSummaries       map[string]string `json:"itemSummaries"`
	}
	var output struct {
		Cards []copyCard `json:"cards"`
	}
	input := struct {
		Cards   []ideasdata.Proposal   `json:"cards"`
		Reviews []ideasdata.Assessment `json:"reviews"`
	}{proposals, reviews}
	if err := r.GenerateJSON(r.Stage(ctx, "idea-repair"), work.Model, ProactiveIdeaRepairPrompt(ctx), input, &output); err != nil {
		return nil, err
	}
	if err := r.ValidateEvidence(ctx, work, packet); err != nil {
		return nil, err
	}
	if len(output.Cards) != len(proposals) {
		return nil, recorderr.ErrInvalid
	}
	// Deep-copy before replacing text. Original card content remains recoverable.
	raw, _ := json.Marshal(proposals)
	var changed []ideasdata.Proposal
	if err := json.Unmarshal(raw, &changed); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, copy := range output.Cards {
		var p *ideasdata.Proposal
		for i := range changed {
			if changed[i].Key == copy.Key {
				p = &changed[i]
			}
		}
		if p == nil || seen[copy.Key] || len(copy.ItemTitles) != len(p.Detail.Items) || len(copy.ItemSummaries) != len(p.Detail.Items) {
			return nil, recorderr.ErrInvalid
		}
		seen[copy.Key] = true
		p.Detail.Title, p.Detail.Summary.Summary = copy.Title, copy.Summary
		p.Detail.Preview.Title, p.Detail.Preview.Description = copy.PreviewTitle, copy.PreviewDescription
		for i := range p.Detail.Items {
			id := p.Detail.Items[i].ID
			p.Detail.Items[i].Title = copy.ItemTitles[id]
			p.Detail.Items[i].Summary = copy.ItemSummaries[id]
		}
		p.Review = nil
		if _, err := ideas.CompileReview(ctx, *p); err != nil {
			return nil, err
		}
	}
	return changed, nil
}

func (r *Service) ReviewProactiveIdeas(ctx context.Context, work workdata.Work, cp *Checkpoint, save func() error) error {
	if cp.IdeaReview != nil && cp.IdeaReview.Complete {
		return nil
	}
	if len(cp.Proposal.Ideas) == 0 {
		cp.IdeaReview = &ideaReviewCheckpoint{Version: 1, Complete: true}
		return save()
	}
	if cp.IdeaReview == nil {
		for i := range cp.Proposal.Ideas {
			cp.Proposal.Ideas[i].Review = nil
		}
		reviews, err := r.assessProactiveIdeas(ctx, work, cp.Packet, cp.Proposal.Ideas)
		if err != nil {
			return err
		}
		cp.IdeaReview = &ideaReviewCheckpoint{Version: 1, Initial: reviews}
		if err := save(); err != nil {
			return err
		}
	}
	review := cp.IdeaReview
	if review.Version != 1 {
		return fmt.Errorf("%w: unknown idea review checkpoint", recorderr.ErrInvalid)
	}
	low := []ideasdata.Proposal{}
	for _, p := range cp.Proposal.Ideas {
		for _, a := range review.Initial {
			if a.Key == p.Key && a.Deliverable() && a.Craft <= 2 {
				low = append(low, p)
			}
		}
	}
	if len(low) > 0 && !review.RepairAttempted {
		// A crash after this durable mark cannot produce unbounded repair calls.
		review.RepairAttempted = true
		if err := save(); err != nil {
			return err
		}
		changed, err := r.repairProactiveIdeaCopy(ctx, work, cp.Packet, low, review.Initial)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var bad proactivitydata.PublicChanges
		if errors.As(err, &bad) {
			return err
		}
		if evidenceErr := r.ValidateEvidence(ctx, work, cp.Packet); evidenceErr != nil {
			return evidenceErr
		}
		if retry.TerminalReason(err) != "" {
			return err
		}
		if err != nil {
			review.RepairFailure = "copy_repair_unavailable"
		} else {
			review.RepairCandidates = changed
		}
		if err := save(); err != nil {
			return err
		}
	}
	if len(review.RepairCandidates) > 0 && review.RepairAssessments == nil && review.RepairFailure == "" {
		assessments, err := r.assessProactiveIdeas(ctx, work, cp.Packet, review.RepairCandidates)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var bad proactivitydata.PublicChanges
		if errors.As(err, &bad) {
			return err
		}
		if evidenceErr := r.ValidateEvidence(ctx, work, cp.Packet); evidenceErr != nil {
			return evidenceErr
		}
		if retry.TerminalReason(err) != "" {
			return err
		}
		if err != nil {
			review.RepairFailure = "copy_recheck_unavailable"
		} else {
			review.RepairAssessments = assessments
		}
		if err := save(); err != nil {
			return err
		}
	}
	accepted := []ideasdata.Proposal{}
	for _, p := range cp.Proposal.Ideas {
		var assessment *ideasdata.Assessment
		for i := range review.Initial {
			if review.Initial[i].Key == p.Key {
				assessment = &review.Initial[i]
			}
		}
		if assessment == nil {
			return recorderr.ErrInvalid
		}
		if !assessment.Deliverable() {
			continue
		}
		for i := range review.RepairAssessments {
			a := &review.RepairAssessments[i]
			if a.Key == p.Key && a.Deliverable() && a.Craft >= 3 {
				for _, candidate := range review.RepairCandidates {
					if candidate.Key == p.Key {
						p = candidate
						assessment = a
					}
				}
			}
		}
		p.Review = assessment
		if err := ideas.CheckReview(ctx, p); err != nil {
			return err
		}
		accepted = append(accepted, p)
	}
	cp.Proposal.Ideas = accepted
	review.Complete = true
	return save()
}
