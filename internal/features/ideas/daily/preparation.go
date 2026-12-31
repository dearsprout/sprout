package daily

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func ProactiveIdeaPreparePrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/prepare") + promptdata.Resolve(ctx, "shared/scene-discovery") + promptdata.Resolve(ctx, "proactivity/ideas-contract")
}

func ProactiveDailySelectPrompt(ctx context.Context) string {
	return observer.ProactiveSelectPrompt(ctx) + "\n" + promptdata.Resolve(ctx, "proactivity/select-ideas")
}

func FilterPreparation(p proactivitydata.Packet, raw json.RawMessage) (proactivitydata.Proposal, []observer.Rejection) {
	var out proactivitydata.Proposal
	var rejected []observer.Rejection
	fields, ok := observer.ProposalObject(raw)
	if !ok {
		rejected = append(rejected, observer.Rejection{Stage: "prepare", Group: "object", Index: -1, Reason: "malformed_object"})
		fields = map[string]json.RawMessage{}
	}
	var bad []observer.Rejection
	out.Ideas, bad = observer.AdmittedCandidates(p, "prepare", "ideas", fields["ideas"], 3,
		func(i ideasdata.Proposal) string { return i.Key }, func(i ideasdata.Proposal) proactivitydata.Proposal {
			return proactivitydata.Proposal{Ideas: []ideasdata.Proposal{i}}
		}, func(i ideasdata.Proposal) error {
			if i.Detail.ExpiresAt == nil {
				return errors.New("missing idea expiry")
			}
			return ideas.ValidateProposals([]ideasdata.Proposal{i})
		})
	rejected = append(rejected, bad...)
	out.RetireIdeas, bad = observer.AdmittedCandidates(p, "prepare", "retireIdeas", fields["retireIdeas"], 8,
		func(i proactivitydata.IdeaRetirement) string { return i.Key }, func(i proactivitydata.IdeaRetirement) proactivitydata.Proposal {
			return proactivitydata.Proposal{RetireIdeas: []proactivitydata.IdeaRetirement{i}}
		}, nil)
	rejected = append(rejected, bad...)
	return out, rejected
}

// Derive names only after ModelPacket removed withheld history.
func ideaCategories(p proactivitydata.Packet) []string {
	var names []string
	seen := map[string]bool{}
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	for _, card := range p.Ideas {
		add(card.Category)
	}
	for _, item := range p.IdeaHistory {
		add(item.Summary.Category)
	}
	return names
}

func (r *Service) prepare(ctx context.Context, w workdata.Work, cp *Checkpoint, check, save func() error) error {
	if cp.IdeaPreparation == nil {
		input := r.ModelInput(ctx, cp.Packet, cp.LocalReports)
		var topics []string
		for i := len(input.Messages) - 1; i >= 0 && len(topics) < 12; i-- {
			if input.Messages[i].Role == "user" {
				topics = append(topics, input.Messages[i].Text)
			}
		}
		input.IdeaIconNames = ideas.IconCandidates(topics)
		input.IdeaCategories = ideaCategories(input.Packet)
		prompt := ProactiveIdeaPreparePrompt(ctx) + "\n" + observer.ProactiveToolsContract(ctx) + "\n" + ideas.PreparationContract(ctx)
		raw, text, invalid, calls, err := r.ObserveJSON(r.Stage(ctx, "idea-prepare"), w.Model, prompt, input)
		if err != nil {
			return err
		}
		if err := check(); err != nil {
			return err
		}
		cp.IdeaPreparation = &observer.ProactivePreparationCheckpoint{Version: 1, Raw: raw, RawText: text, RawFailure: invalid, RawCalls: calls}
		if err := save(); err != nil {
			return err
		}
	}
	if err := check(); err != nil {
		return err
	}
	prepared := cp.IdeaPreparation
	if _, ok := observer.ProposalObject(prepared.Raw); !ok || prepared.RawFailure != "" {
		return observer.ErrSelection
	}
	proposal, rejected := FilterPreparation(cp.Packet, prepared.Raw)
	prepared.Rejected = rejected
	proposal.Opportunities = cp.Drafts
	cp.Drafts = nil
	if err := cp.Packet.Validate(proposal); err != nil {
		return err
	}
	cp.Proposal = &proposal
	return save()
}
