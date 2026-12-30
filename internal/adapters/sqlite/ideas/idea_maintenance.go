package ideas

import (
	"context"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"

	"time"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func loadMaintenanceCandidates(ctx context.Context, tx *common.Tx, p proactivitydata.Packet, retired []proactivitydata.IdeaRetirement) ([]proactivitydata.IdeaMaintenanceCandidate, error) {
	rows, err := tx.QueryContext(ctx, `SELECT i.idea_id,i.idea_key,i.detail_json,i.sections_json,i.build_spec_json,i.created_at,i.local_research_json,`+transaction.EffectiveIdeaLocal+`,
 COALESCE((SELECT max(r.reconciliation_seq) FROM idea_reconciliations r WHERE r.idea_id=i.idea_id),0),i.capability_research_json,i.public_sources_json,i.connector_sources_json,i.source_context_json
 FROM active_ideas i WHERE i.owner_session_id=?1 AND i.is_active ORDER BY i.created_at DESC,i.idea_id LIMIT 100`, p.SessionID)
	if err != nil {
		return nil, err
	}
	items, err := common.CollectRows(rows, func(row common.Scanner) (proactivitydata.MaintenanceRow, error) {
		var item proactivitydata.MaintenanceRow
		c := &item.Candidate
		err := row.Scan(&c.IdeaID, &c.Key, common.JsonInto(&c.Detail), common.JsonInto(&c.Sections), common.JsonInto(&c.Build), common.TimeInto(&c.AuthoredAt), common.JsonInto(&item.Original), common.JsonInto(&c.EffectiveLocal), &c.PreviousRevision, common.JsonInto(&item.Capability), common.JsonInto(&item.Public), common.JsonInto(&item.Connectors), common.JsonInto(&item.Context))
		return item, err
	})
	if err != nil {
		return nil, err
	}
	return tx.Rules.Proactivity.MaintenanceCandidates(ctx, p, items, retired, maintenanceChecks{tx, p.SessionID})
}

type maintenanceChecks struct {
	tx      *common.Tx
	session string
}

func (c maintenanceChecks) Skills(ctx context.Context, r *proactivitydata.CapabilityResearch) error {
	return transaction.TransactionCapabilityResearchCurrent(ctx, c.tx, c.session, r)
}

func (c maintenanceChecks) Connectors(ctx context.Context, s []proactivitydata.ConnectorSource) (bool, error) {
	return transaction.ConnectorResearchSourcesCurrent(ctx, c.tx, c.session, common.TransactionResearchPlans(c.tx), s, time.Now())
}

func (c maintenanceChecks) Maintenance(ctx context.Context, r *proactivitydata.LocalResearch) (*proactivitydata.LocalResearch, bool, error) {
	return transaction.MaintenanceSources(ctx, c.tx, c.session, r)
}

func maintenancePacketCurrent(ctx context.Context, tx *common.Tx, w workdata.Work, p proactivitydata.Packet) error {
	if w.Kind != workdata.KindIdeas || w.SessionID != p.SessionID {
		return recorderr.ErrInvalid
	}
	if _, err := transaction.AssertLease(ctx, tx, w); err != nil {
		return err
	}
	if err := localPacketCurrent(ctx, tx, w, p); err != nil {
		return err
	}
	if err := transaction.TransactionCapabilityResearchCurrent(ctx, tx, w.SessionID, p.CapabilityResearch); err != nil {
		return err
	}
	current, err := transaction.ConnectorResearchSourcesCurrent(ctx, tx, w.SessionID, common.TransactionResearchPlans(tx), p.ConnectorSources, time.Now())
	if err != nil {
		return err
	}
	if !current || !proactivitydata.ConnectorResearchProven(ctx, p.ConnectorSources) {
		return recorderr.ErrConflict
	}
	return nil
}

var errMaintenanceAdmissionChanged = errors.New("maintenance admission changed before apply")

func ValidateIdeaMaintenanceApply(ctx context.Context, tx *common.Tx, p proactivitydata.Packet, proposal proactivitydata.Proposal) error {
	b := p.IdeaMaintenance
	if b == nil {
		return nil
	}
	initialExclusions := len(b.Exclusions)
	if len(b.Candidates) > proactivitydata.IdeaMaintenanceLimit || len(b.Results) > len(b.Candidates) || proactivitydata.Digest(b.Retirements) != proactivitydata.Digest(proposal.RetireIdeas) {
		return recorderr.ErrInvalid
	}
	if b.Version != 2 {
		return recorderr.ErrInvalid
	}
	{
		if !proactivitydata.MaintenanceExclusionsValid(b.Candidates, b.Exclusions) {
			return recorderr.ErrInvalid
		}
		if err := SettleMaintenanceProofs(ctx, tx, p.SessionID, b, "commit"); err != nil {
			return err
		}
	}
	current, err := loadMaintenanceCandidates(ctx, tx, p, proposal.RetireIdeas)
	if err != nil {
		return err
	}
	if err := tx.Rules.Proactivity.CheckMaintenanceResults(*b, p, current); err != nil {
		return err
	}
	if len(b.Exclusions) > initialExclusions {
		return errMaintenanceAdmissionChanged
	}
	return nil
}

// Bind only current host-read values. Bookkeeping commits independently.
func applyIdeaMaintenance(ctx context.Context, tx *common.Tx, w workdata.Work, p proactivitydata.Packet) error {
	b := p.IdeaMaintenance
	if b == nil {
		return nil
	}
	for _, result := range b.Results {
		d, review := result.Decision, result.Review
		if !review.Approve || proactivitydata.MaintenanceExcluded(b.Exclusions, d.IdeaID) {
			continue
		}
		var candidate proactivitydata.IdeaMaintenanceCandidate
		for _, c := range b.Candidates {
			if c.IdeaID == d.IdeaID {
				candidate = c
			}
		}
		local := candidate.EffectiveLocal
		if err := transaction.LocalResearchCurrent(ctx, tx, w.SessionID, local); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO idea_reconciliations(idea_id,work_id,previous_revision,contract_sha256,original_local_sha256,effective_local_json,decision_json,review_json)
 VALUES(?1,?2,?3,?4,?5,?6,?7,?8)`, d.IdeaID, w.ID, candidate.PreviousRevision, candidate.ContractDigest, candidate.OriginalLocalDigest, common.JsonBind(local), common.JsonBind(d), common.JsonBind(review)); err != nil {
			return err
		}
		if !d.Retain {
			if _, err := tx.ExecContext(ctx, `UPDATE ideas SET is_active=false,retired_at=utc_now() WHERE idea_id=?1 AND owner_session_id=?2 AND is_active`, d.IdeaID, w.SessionID); err != nil {
				return err
			}
		}
	}
	return nil
}
