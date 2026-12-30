// Package daily owns daily idea preparation, review and publication.
package daily

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type store interface {
	ProactivePacket(context.Context, workdata.Work) (data.Packet, error)
	IdeaResearch(context.Context, workdata.Work) (json.RawMessage, bool, error)
	FinishIdeas(context.Context, workdata.Work, data.Packet, data.Proposal, data.Selection) error
}

type Service struct{ *observer.Service }

func New(base *observer.Service) *Service {
	return &Service{base.WithRole(ideasdata.WorkKind)}
}

type Checkpoint struct {
	observer.ProactiveCheckpoint
	DailyVersion    int                                      `json:"dailyVersion"`
	Drafts          []data.Opportunity                       `json:"drafts,omitempty"`
	IdeaPreparation *observer.ProactivePreparationCheckpoint `json:"ideaPreparation,omitempty"`
	IdeaReview      *ideaReviewCheckpoint                    `json:"ideaReview,omitempty"`
	IdeaMaintenance *ProactiveIdeaMaintenanceCheckpoint      `json:"ideaMaintenance,omitempty"`
}

func (cp Checkpoint) valid(session string) bool {
	if cp.DailyVersion != 1 || !cp.ValidResearch(session) || cp.Preparation != nil {
		return false
	}
	if cp.LocalReports != nil && (observer.ValidateLocalFindings(cp.Packet, cp.LocalReports.User, false, false) != nil || observer.ValidateLocalFindings(cp.Packet, cp.LocalReports.Goals, true, false) != nil) {
		return false
	}
	if cp.IdeaPreparation != nil && (cp.IdeaPreparation.Version != 1 || !json.Valid(cp.IdeaPreparation.Raw) || !cp.CompleteResearch()) {
		return false
	}
	if cp.Proposal != nil && (cp.IdeaPreparation == nil || len(cp.Drafts) > 0 || cp.Packet.Validate(*cp.Proposal) != nil) {
		return false
	}
	if cp.IdeaReview != nil && (cp.Proposal == nil || cp.IdeaReview.Version != 1) {
		return false
	}
	if cp.Selection != nil {
		if cp.IdeaReview == nil || !cp.IdeaReview.Complete {
			return false
		}
		if _, err := cp.Proposal.Selected(*cp.Selection); err != nil {
			return false
		}
	}
	return cp.IdeaMaintenance == nil || cp.Selection != nil && cp.IdeaMaintenance.ValidShape()
}

func (cp *Checkpoint) dropPublic(bad data.PublicChanges, save func() error) error {
	if !bad.Remove(&cp.Packet, cp.Proposal, cp.Selection) {
		return record.ErrInvalid
	}
	cp.Drafts = slices.DeleteFunc(cp.Drafts, func(o data.Opportunity) bool { return bad.Affects(o.EvidenceSourceIDs) })
	if review := cp.IdeaReview; review != nil {
		review.RepairCandidates = slices.DeleteFunc(review.RepairCandidates, func(i ideasdata.Proposal) bool { return bad.Affects(i.EvidenceSourceIDs) })
	}
	return save()
}

func (r *Service) Execute(ctx context.Context, w workdata.Work) error {
	err := r.execute(ctx, w)
	if ctx.Err() == nil {
		if errors.Is(err, observer.ErrSelection) {
			return r.Store.Finish(ctx, w, "", data.PreparationExhausted)
		}
		if reason := retry.TerminalReason(err); reason != "" {
			return r.Store.Finish(ctx, w, "", reason)
		}
	}
	return err
}

func (r *Service) execute(ctx context.Context, w workdata.Work) error {
	db, ok := r.Store.(store)
	if !ok || w.Kind != ideasdata.WorkKind {
		return r.Store.Finish(ctx, w, "", "background preparation unavailable")
	}
	var cp Checkpoint
	if w.Resume != nil {
		if json.Unmarshal(w.Resume.Records[ideasdata.WorkKind], &cp) != nil || !cp.valid(w.SessionID) {
			return r.Store.Finish(ctx, w, "", "background checkpoint is not recoverable")
		}
	} else {
		p, err := db.ProactivePacket(ctx, w)
		if err != nil {
			return r.SourceFailure(ctx, w, err)
		}
		cp.Packet, cp.Version, cp.DailyVersion = p, observer.CheckpointVersion, 1
	}
	if cp.Packet.UserContext != nil && cp.Packet.UserContext.Unavailable {
		return r.Store.Finish(ctx, w, "", "background context unavailable")
	}
	if w.Failures >= r.MaxFailures && (cp.Selection == nil || cp.IdeaMaintenance == nil || !cp.IdeaMaintenance.Done) {
		return r.Store.Finish(ctx, w, "", data.PreparationExhausted)
	}
	save := func() error {
		raw, err := json.Marshal(cp)
		if err != nil {
			return err
		}
		return r.Store.SaveObservation(ctx, w, raw)
	}
	check := func() error {
		err := r.ValidateEvidence(ctx, w, cp.Packet)
		var bad data.PublicChanges
		if errors.As(err, &bad) {
			return cp.dropPublic(bad, save)
		}
		return err
	}
	fail := func(err error) error { return r.SourceFailure(ctx, w, err) }
	if ok, err := r.Resolve(ctx, w, &cp.ProactiveCheckpoint, w.Resume != nil, save); !ok {
		return err
	}
	if cp.Proposal == nil {
		if cp.LocalStage == "" {
			raw, paired, err := db.IdeaResearch(ctx, w)
			if err != nil {
				return fail(err)
			}
			if len(raw) > 0 {
				if err := r.restore(ctx, w, &cp, raw, paired, save); err != nil {
					return fail(err)
				}
			}
		}
		if err := check(); err != nil {
			return fail(err)
		}
		if !cp.CompleteResearch() {
			if err := r.Research(ctx, w, &cp.ProactiveCheckpoint, save); err != nil {
				return fail(err)
			}
		}
		if err := check(); err != nil {
			return fail(err)
		}
		if err := r.prepare(ctx, w, &cp, check, save); err != nil {
			return fail(err)
		}
	}
	for {
		if err := check(); err != nil {
			return fail(err)
		}
		err := r.ReviewProactiveIdeas(ctx, w, &cp, save)
		var bad data.PublicChanges
		if !errors.As(err, &bad) {
			if err != nil && !errors.Is(err, record.ErrInvalid) {
				return fail(err)
			}
			if err != nil {
				return err
			}
			break
		}
		if err := cp.dropPublic(bad, save); err != nil {
			return fail(err)
		}
	}
	if err := check(); err != nil {
		return fail(err)
	}
	if cp.Selection == nil {
		if err := r.Select(ctx, w, &cp.ProactiveCheckpoint, save, r.ModelInput(ctx, cp.Packet, cp.LocalReports), ProactiveDailySelectPrompt(ctx), ideas.PreparationContract(ctx)); err != nil {
			return err
		}
	}
	if err := check(); err != nil {
		return fail(err)
	}
	if err := r.PrepareProactiveIdeaMaintenance(ctx, w, &cp.Packet, cp.Proposal, cp.Selection, &cp.IdeaMaintenance, save); err != nil {
		return fail(err)
	}
	if err := db.FinishIdeas(ctx, w, cp.Packet, *cp.Proposal, *cp.Selection); err != nil {
		return fail(err)
	}
	return nil
}
