package ideas

import (
	"context"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *IdeasStore) ReadMaintenance(ctx context.Context, w workdata.Work, p proactivitydata.Packet, retired []proactivitydata.IdeaRetirement, out *proactivitydata.IdeaMaintenanceAdmission, initial bool) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if err := maintenancePacketCurrent(ctx, tx, w, p); err != nil {
			return err
		}
		current, err := loadMaintenanceCandidates(ctx, tx, p, retired)
		if err != nil {
			return err
		}
		if initial {
			out.Candidates = current
		} else if err = tx.Rules.Proactivity.CompareMaintenanceCandidates(out.Candidates, current); err != nil {
			return err
		}
		out.Exclusions, err = maintenanceWorkExclusions(ctx, tx, w, out.Candidates, out.Exclusions)
		return err
	})
}

func (s *IdeasStore) RecheckMaintenance(ctx context.Context, w workdata.Work, p proactivitydata.Packet, retired []proactivitydata.IdeaRetirement, out *proactivitydata.IdeaMaintenanceAdmission, stage string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if err := maintenancePacketCurrent(ctx, tx, w, p); err != nil {
			return err
		}
		current, err := loadMaintenanceCandidates(ctx, tx, p, retired)
		if err != nil {
			return err
		}
		if err = tx.Rules.Proactivity.CompareMaintenanceCandidates(out.Candidates, current); err != nil {
			return err
		}
		batch := proactivitydata.IdeaMaintenanceBatch{Candidates: out.Candidates, Exclusions: out.Exclusions}
		if err = SettleMaintenanceProofs(ctx, tx, p.SessionID, &batch, stage); err != nil {
			return err
		}
		out.Exclusions = batch.Exclusions
		return nil
	})
}

func (s *IdeasStore) MaintenanceSources(ctx context.Context, id, session string) ([]proactivitydata.PublicSource, error) {
	var values []proactivitydata.PublicSource
	if err := s.Pool.QueryRowContext(ctx, `SELECT public_sources_json FROM active_ideas WHERE idea_id=?1 AND owner_session_id=?2 AND is_active`, id, session).Scan(common.JsonInto(&values)); err != nil {
		return nil, transaction.Missing(err)
	}
	return values, nil
}

// A proof can expire while waiting for the commit lock. Never read HTTP from
// here: suppress that card, while preserving independently valid writes.
func SettleMaintenanceProofs(ctx context.Context, tx *common.Tx, session string, b *proactivitydata.IdeaMaintenanceBatch, stage string) error {
	for _, c := range b.Candidates {
		var sources []proactivitydata.PublicSource
		if err := tx.QueryRowContext(ctx, `SELECT public_sources_json FROM active_ideas WHERE idea_id=?1 AND owner_session_id=?2 AND is_active`, c.IdeaID, session).Scan(common.JsonInto(&sources)); err != nil {
			return transaction.Missing(err)
		}
		if proactivitydata.Digest(sources) != c.PublicSourcesDigest {
			return recorderr.ErrConflict
		}
		if proactivitydata.MaintenanceExcluded(b.Exclusions, c.IdeaID) {
			continue
		}
		if !proactivitydata.PublicResearchProven(ctx, session, sources) {
			reason := "public_unverified"
			if !proactivitydata.SourcesCurrent(sources, time.Now()) {
				reason = "public_expired"
			}
			b.Exclusions = append(b.Exclusions, proactivitydata.MaintenanceExclusion(c, reason, stage))
		}
	}
	return nil
}

// This private work-local ledger survives an unsuccessful final transaction.
// It contains only exclusions, never read proofs or successful apply receipts.
// Runtime checkpoints remain unchanged: on every boundary the store merges the
// ledger before any card is read or sent to a model. Final packet records the
// complete structured batch and replaces this temporary private JSON field.
func maintenanceWorkExclusions(ctx context.Context, tx *common.Tx, w workdata.Work, candidates []proactivitydata.IdeaMaintenanceCandidate, excluded []proactivitydata.IdeaMaintenanceExclusion) ([]proactivitydata.IdeaMaintenanceExclusion, error) {
	var recorded []proactivitydata.IdeaMaintenanceExclusion
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(packet_json->'maintenanceExclusions','[]') FROM proactivity_checks WHERE work_id=?1 AND session_id=?2`, w.ID, w.SessionID).Scan(common.JsonInto(&recorded)); err != nil {
		return nil, transaction.Missing(err)
	}
	return tx.Rules.Proactivity.MergeExclusions(candidates, excluded, recorded)
}

func (s *IdeasStore) PersistMaintenanceExclusions(ctx context.Context, w workdata.Work, b *proactivitydata.IdeaMaintenanceBatch) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, w); err != nil {
			return err
		}
		merged, err := maintenanceWorkExclusions(ctx, tx, w, b.Candidates, b.Exclusions)
		if err != nil {
			return err
		}
		b.Exclusions = merged
		if len(merged) == 0 {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE proactivity_checks SET packet_json=json_set(packet_json,'$.maintenanceExclusions',json(?3)) WHERE work_id=?1 AND session_id=?2`, w.ID, w.SessionID, common.JsonBind(merged))
		return err
	})
}

// Proof expiry discovered under the writer lock is persisted before any
// output writes. A rollback cannot make a subsequent retry re-admit that card.
func (s *IdeasStore) ApplyWithMaintenanceAdmission(ctx context.Context, w workdata.Work, b *proactivitydata.IdeaMaintenanceBatch, apply func(*common.Tx) error) error {
	for attempts := 0; attempts <= proactivitydata.IdeaMaintenanceLimit; attempts++ {
		before := 0
		if b != nil {
			before = len(b.Exclusions)
		}
		err := s.Write(ctx, apply)
		if !errors.Is(err, errMaintenanceAdmissionChanged) {
			return err
		}
		if b == nil || b.Version != 2 || len(b.Exclusions) <= before {
			return recorderr.ErrInvalid
		}
		if err = s.PersistMaintenanceExclusions(ctx, w, b); err != nil {
			return err
		}
	}
	return recorderr.ErrInvalid
}
