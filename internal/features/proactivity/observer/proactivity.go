package observer

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func ProactivePreparePrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/prepare") + promptdata.Resolve(ctx, "proactivity/prepare-chat")
}

func ProactiveSelectPrompt(ctx context.Context) string {
	return ProactiveToolsContract(ctx) + "\n" + promptdata.Resolve(ctx, "proactivity/select")
}

func ProactiveToolsContract(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/host-tools")
}

const CheckpointVersion = 9

type proactiveStore interface {
	TransferOpportunities(context.Context, workdata.Work) (bool, error)
	ProactivePacket(context.Context, workdata.Work) (proactivitydata.Packet, error)
	FinishProactivity(context.Context, workdata.Work, proactivitydata.Packet, proactivitydata.Proposal, proactivitydata.Selection) error
}
type ProactiveCheckpoint struct {
	Preparation    *ProactivePreparationCheckpoint `json:"preparation,omitempty"`
	Version        int                             `json:"version"`
	Packet         proactivitydata.Packet          `json:"packet"`
	Proposal       *proactivitydata.Proposal       `json:"proposal,omitempty"`
	Selection      *proactivitydata.Selection      `json:"selection,omitempty"`
	ResearchStatus string                          `json:"researchStatus,omitempty"`
	LocalStage     string                          `json:"localStage,omitempty"`
	LocalQueries   []proactivitydata.LocalQuery    `json:"localQueries,omitempty"`
	LocalReports   *localReports                   `json:"localReports,omitempty"`
}

func (r *Service) Execute(ctx context.Context, work workdata.Work) error {
	err := r.execute(ctx, work)
	// A provider refusal is a terminal observation, not a worker failure.
	if reason := retry.TerminalReason(err); reason != "" && ctx.Err() == nil {
		return r.Store.Finish(ctx, work, "", reason)
	}
	return err
}

func (r *Service) execute(ctx context.Context, work workdata.Work) error {
	store, ok := r.Store.(proactiveStore)
	if !ok {
		return r.Store.Finish(ctx, work, "", "background preparation unavailable")
	}
	cp := ProactiveCheckpoint{Version: CheckpointVersion}
	resuming := work.Resume != nil
	if resuming {
		cp = ProactiveCheckpoint{}
		if json.Unmarshal(work.Resume.Records["observation"], &cp) != nil || cp.Version != CheckpointVersion || cp.Packet.SessionID != work.SessionID {
			return r.Store.Finish(ctx, work, "", "background checkpoint is not recoverable")
		}
	} else {
		p, err := store.ProactivePacket(ctx, work)
		if errors.Is(err, recorderr.ErrInvalid) {
			return r.Store.Finish(ctx, work, "", "background packet is not recoverable")
		}
		if err != nil {
			return err
		}
		cp.Packet = p
	}
	if resuming && !cp.ValidDraft(work.SessionID) {
		return r.Store.Finish(ctx, work, "", "background checkpoint is not recoverable")
	}
	if cp.LocalReports != nil {
		if cp.LocalStage != "complete" && cp.Proposal != nil || ValidateLocalFindings(cp.Packet, cp.LocalReports.User, false, false) != nil || ValidateLocalFindings(cp.Packet, cp.LocalReports.Goals, true, false) != nil {
			return r.Store.Finish(ctx, work, "", "invalid local research checkpoint")
		}
	}
	if cp.Packet.UserContext != nil && cp.Packet.UserContext.Unavailable {
		return r.Store.Finish(ctx, work, "", "background context unavailable")
	}
	save := func() error {
		raw, err := json.Marshal(cp)
		if err != nil {
			return err
		}
		return r.Store.SaveObservation(ctx, work, raw)
	}
	if work.Failures >= r.MaxFailures && cp.Selection == nil {
		return r.Store.Finish(ctx, work, "", proactivitydata.PreparationExhausted)
	}
	checkSources := func() error { return r.checkpointEvidence(ctx, work, &cp, save) }
	sourceFailure := func(err error) error { return r.SourceFailure(ctx, work, err) }
	if ok, err := r.Resolve(ctx, work, &cp, resuming, save); !ok {
		return err
	}
	if cp.Proposal == nil {
		if err := checkSources(); err != nil {
			return sourceFailure(err)
		}
		if err := r.Research(ctx, work, &cp, save); err != nil {
			return sourceFailure(err)
		}
		if err := r.PrepareProactiveOutputs(ctx, work, &cp, save); err != nil {
			return sourceFailure(err)
		}
	}
	if err := checkSources(); err != nil {
		return sourceFailure(err)
	}
	if cp.Selection == nil {
		if moved, err := store.TransferOpportunities(ctx, work); err != nil || moved {
			return err
		}
		packet := r.ModelInput(ctx, cp.Packet, cp.LocalReports)
		packet.Ideas, packet.IdeaHistory, packet.IdeaFeedback, packet.Capabilities = nil, nil, nil, nil
		if err := r.Select(ctx, work, &cp, save, packet, ProactiveSelectPrompt(ctx), ""); err != nil {
			if errors.Is(err, ErrSelection) {
				return r.Store.Finish(ctx, work, "", proactivitydata.PreparationExhausted)
			}
			return err
		}
	}
	if err := checkSources(); err != nil {
		return sourceFailure(err)
	}
	if err := store.FinishProactivity(ctx, work, cp.Packet, *cp.Proposal, *cp.Selection); err != nil {
		return sourceFailure(err)
	}
	return nil
}

func (r *Service) SourceFailure(ctx context.Context, work workdata.Work, err error) error {
	if errors.Is(err, recorderr.ErrInvalid) {
		return r.Store.Finish(ctx, work, "", "background checkpoint or evidence is not recoverable")
	}
	if errors.Is(err, recorderr.ErrConflict) {
		return r.Store.Finish(ctx, work, "", proactivitydata.EvidenceChanged)
	}
	if errors.Is(err, skills.ErrUnavailable) || errors.Is(err, connectorcontract.ErrPermissionDenied) || errors.Is(err, connectorcontract.ErrApprovalRequired) ||
		(work.Failures >= r.MaxFailures && errors.Is(err, connectorcontract.ErrUnavailable)) {
		return r.Store.Finish(ctx, work, "", "connector research no longer available")
	}
	return err
}

func (r *Service) Resolve(ctx context.Context, work workdata.Work, cp *ProactiveCheckpoint, resuming bool, save func() error) (bool, error) {
	if !resuming && (len(cp.Packet.ConnectorSources) > 0 || cp.Packet.ConnectorResolution != nil) {
		if resolver, ok := r.Store.(interface {
			ResolveProactiveSources(context.Context, workdata.Work, proactivitydata.Packet) (proactivitydata.Packet, error)
		}); ok {
			packet, err := resolver.ResolveProactiveSources(ctx, work, cp.Packet)
			if errors.Is(err, recorderr.ErrConflict) {
				return false, r.Store.Finish(ctx, work, "", proactivitydata.ContextChanged)
			}
			if err != nil {
				return false, r.SourceFailure(ctx, work, err)
			}
			cp.Packet = packet
			// Persist before any chooser or model consumes the reduced packet.
			// A resume always validates this exact evidence; it never drops more.
			if err := save(); err != nil {
				return false, err
			}
		} else {
			return false, r.Store.Finish(ctx, work, "", "background source resolution unavailable")
		}
	}
	if cp.Packet.ConnectorResolution != nil && cp.Packet.ConnectorResolution.NoNewFacts {
		return false, r.Store.Finish(ctx, work, "", "")
	}
	if cp.Packet.ConnectorResolution != nil && len(cp.Packet.ConnectorSources) == 0 {
		hasLocalEvidence := len(cp.Packet.Apps) > 0 || cp.Packet.UserContext != nil && strings.TrimSpace(cp.Packet.UserContext.Memory) != ""
		for _, message := range cp.Packet.Messages {
			hasLocalEvidence = hasLocalEvidence || message.Role == "user"
		}
		if !hasLocalEvidence {
			return false, r.Store.Finish(ctx, work, "", "background sources unavailable; no independent local evidence")
		}
	}

	return true, nil
}

func (r *Service) Research(ctx context.Context, work workdata.Work, cp *ProactiveCheckpoint, save func() error) error {
	if cp.LocalStage != "complete" {
		if err := r.PrepareProactiveLocal(ctx, work, cp, save); err != nil {
			return err
		}
	}
	if cp.Packet.CapabilityResearch == nil || cp.Packet.CapabilityResearch.Status != "complete" {
		if err := r.PrepareProactiveCapabilities(ctx, work, cp.Packet, &cp.Packet.CapabilityResearch, save); err != nil {
			return err
		}
	}
	if err := r.prepareProactiveResearch(ctx, work, cp, save); err != nil {
		return err
	}

	return nil
}

func (r *Service) Select(ctx context.Context, work workdata.Work, cp *ProactiveCheckpoint, save func() error, packet ModelPacket, prompt, contract string) error {
	var selection proactivitydata.Selection
	// A joint selection also reviews chat opportunities from the original packet.
	if cp.Packet.CheckDue || cp.Packet.NewFacts || len(cp.Proposal.Opportunities) > 0 {
		packet.Apps, packet.FollowupGuidance = cp.Packet.Apps, cp.Packet.FollowupGuidance
	}
	input := struct {
		BuildContract string                   `json:"buildContract,omitempty"`
		Packet        ModelPacket              `json:"packet"`
		Proposal      proactivitydata.Proposal `json:"proposal"`
	}{contract, packet, *cp.Proposal}
	if err := r.GenerateJSON(r.Stage(ctx, "select"), work.Model, prompt, packetInput(packet.Packet, input), &selection); err != nil {
		return err
	}
	if _, err := cp.Proposal.Selected(selection); err != nil {
		return ErrSelection
	}
	if err := cp.Proposal.FilterOutputs(selection); err != nil {
		return ErrSelection
	}
	cp.Selection = &selection
	return save()
}

var ErrSelection = errors.New("invalid background selection")

// Checkpoint stages must agree before a resumed run can call any model or reader.
func (cp ProactiveCheckpoint) ValidResearch(session string) bool {
	if cp.Version != CheckpointVersion || cp.Packet.SessionID != session || cp.Packet.Signature == "" || cp.Packet.ObservedAt.IsZero() || cp.Packet.LocalResearch == nil || !cp.Packet.LocalResearch.Valid(session) || !cp.Packet.Research.Valid() || !cp.Packet.CapabilityResearch.Valid(session) {
		return false
	}
	switch cp.LocalStage {
	case "", "selected":
		if cp.LocalReports != nil {
			return false
		}
	case "retrieved", "user_reported", "complete":
		if cp.LocalReports == nil {
			return false
		}
	default:
		return false
	}
	return true
}

func (cp ProactiveCheckpoint) CompleteResearch() bool {
	return cp.LocalStage == "complete" && cp.Packet.CapabilityResearch != nil && cp.Packet.CapabilityResearch.Status == "complete" && (cp.ResearchStatus == "complete" || cp.ResearchStatus == "unavailable")
}

func (cp ProactiveCheckpoint) ValidDraft(session string) bool {
	if !cp.ValidResearch(session) || cp.Packet.IdeaMaintenance != nil {
		return false
	}
	if cp.Preparation != nil && (cp.Preparation.Version != 1 || !json.Valid(cp.Preparation.Raw) || !cp.CompleteResearch()) {
		return false
	}
	if cp.Proposal != nil && (cp.Preparation == nil || len(cp.Proposal.Ideas)+len(cp.Proposal.RetireIdeas) != 0 || cp.Packet.Validate(*cp.Proposal) != nil) {
		return false
	}
	if cp.Selection != nil {
		if cp.Proposal == nil {
			return false
		}
		if _, err := cp.Proposal.Selected(*cp.Selection); err != nil {
			return false
		}
	}
	return true
}
