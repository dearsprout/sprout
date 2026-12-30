package ideas

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	deliverydata "github.com/dearsprout/sprout/internal/features/delivery/contract"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func (s *IdeasStore) PrepareSelection(ctx context.Context, work workdata.Work, b *proactivitydata.IdeaMaintenanceBatch) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		if b != nil {
			var err error
			b.Exclusions, err = maintenanceWorkExclusions(ctx, tx, work, b.Candidates, b.Exclusions)
			return err
		}
		return nil
	})
}

func (s *IdeasStore) CommitSelection(ctx context.Context, work workdata.Work, prepared proactivitydata.PreparedSelection) error {
	p, proposal, selection := prepared.Packet, prepared.Proposal, prepared.Selection
	apply := func(tx *common.Tx) error {
		agent, err := transaction.AssertLease(ctx, tx, work)
		if err != nil {
			return err
		}
		localErr := localPacketCurrent(ctx, tx, work, p)
		if localErr != nil && !errors.Is(localErr, recorderr.ErrConflict) && !errors.Is(localErr, recorderr.ErrInvalid) {
			return localErr
		}
		reason := selection.Reason
		connectorCurrent, err := transaction.ConnectorResearchSourcesCurrent(ctx, tx, work.SessionID, common.TransactionResearchPlans(tx), p.ConnectorSources, time.Now())
		if err != nil {
			return err
		}
		if err := transaction.TransactionCapabilityResearchCurrent(ctx, tx, work.SessionID, p.CapabilityResearch); err != nil {
			return err
		}
		if localErr != nil || !connectorCurrent || !proactivitydata.ConnectorResearchProven(ctx, p.ConnectorSources) || !p.ConnectorEvidenceCurrent(proposal, time.Now()) {
			telemetry.Logger(ctx).InfoContext(ctx, proactivitydata.EvidenceChangeEvent, "reason", "source_or_permission_changed")
			return transaction.Terminalize(ctx, tx, work.ID, agent, "failed", "", proactivitydata.EvidenceChanged)
		}
		if err := tx.Rules.Proactivity.SettleSelection(ctx, &prepared); err != nil {
			return err
		}
		p, proposal, selection = prepared.Packet, prepared.Proposal, prepared.Selection
		ideasDropped := false
		if work.Kind == ideasdata.WorkKind {
			var allowed bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM idea_schedules JOIN active_work_items USING(session_id,work_id) WHERE session_id=?1 AND work_id=?2 AND kind='ideas' AND admitted_date>(SELECT max(last_success_date) FROM idea_schedules) AND (mode='paired' OR ?3=0))`, work.SessionID, work.ID, len(proposal.Opportunities)).Scan(&allowed); err != nil {
				return err
			}
			if !allowed {
				return recorderr.ErrConflict
			}
			// A card is directly visible, with no later conversation review. Never
			// publish a stale promise on superseded memory, feedback or goal evidence.
			current, err := transaction.BackgroundPacket(ctx, tx, work.SessionID, time.Now(), true, p.ConnectorSources)
			if err != nil {
				return err
			}
			exact := transaction.LocalResearchCurrent(ctx, tx, work.SessionID, p.LocalResearch)
			if exact != nil && !errors.Is(exact, recorderr.ErrConflict) {
				return exact
			}
			if exact != nil || proactivitydata.Digest(current.Trigger) != proactivitydata.Digest(p.Trigger) {
				// Leave discarded ideas for the next daily pass.
				ideasDropped = true
				proposal.Ideas, proposal.RetireIdeas, p.IdeaMaintenance = nil, nil, nil
			}
			if err := ValidateIdeaMaintenanceApply(ctx, tx, p, proposal); err != nil {
				return err
			}
			if err := applyIdeaMaintenance(ctx, tx, work, p); err != nil {
				return err
			}
			if err := ApplyProactiveIdeasWithConnectors(ctx, tx, work.SessionID, proposal.Ideas, time.Now(), p); err != nil {
				return err
			}
			for _, r := range proposal.RetireIdeas {
				if _, err := tx.ExecContext(ctx, `UPDATE ideas SET is_active=false,retired_at=utc_now() WHERE owner_session_id=?1 AND idea_key=?2 AND is_active`, work.SessionID, r.Key); err != nil {
					return err
				}
			}
		} else if len(proposal.Ideas)+len(proposal.RetireIdeas) != 0 || p.IdeaMaintenance != nil {
			return recorderr.ErrInvalid
		}
		p.Evaluation = tx.Rules.Proactivity.NextEvaluation(p)
		if work.Kind == ideasdata.WorkKind {
			_, err = tx.ExecContext(ctx, `UPDATE idea_schedules SET last_success_date=admitted_date,is_pending=?2,admitted_date='',research_work_id=NULL WHERE work_id=?1`, work.ID, ideasDropped)
		} else if p.NewFacts {
			_, err = tx.ExecContext(ctx, `UPDATE idea_schedules SET is_pending=1,research_work_id=?1,admitted_date='' WHERE work_id=?1`, work.ID)
		}
		if err != nil {
			return err
		}
		for _, o := range proposal.Opportunities {
			plan, err := tx.Rules.Proactivity.PlanDelivery(prepared, o, time.Now)
			if err != nil {
				return err
			}
			status, key, sources, connectorSources := plan.State, plan.Key, plan.Public, plan.Connectors
			evidence := struct {
				Messages     []proactivitydata.Citation    `json:"evidence,omitempty"`
				Apps         []proactivitydata.AppCitation `json:"evidenceApps,omitempty"`
				ReviewReason string                        `json:"reviewReason,omitempty"`
			}{Messages: o.Evidence, Apps: o.EvidenceApps}
			if status == "suppressed" {
				evidence.ReviewReason = tx.Rules.Proactivity.RejectionReason(selection, o.Key)
			}
			tag, err := tx.ExecContext(ctx, `INSERT INTO proactivity_opportunities
     (session_id,opportunity_id,work_id,evidence_json,context_sha256,status,draft,reason,expires_at,delivery_id,public_sources_json,connector_sources_json,capability_research_json,local_research_json)
     VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14) ON CONFLICT(session_id,opportunity_id) DO UPDATE SET
 work_id=excluded.work_id,evidence_json=excluded.evidence_json,context_sha256=excluded.context_sha256,
 status=excluded.status,draft=excluded.draft,reason=excluded.reason,expires_at=excluded.expires_at,created_at=utc_now(),public_sources_json=excluded.public_sources_json,connector_sources_json=excluded.connector_sources_json,capability_research_json=excluded.capability_research_json,local_research_json=excluded.local_research_json
 WHERE proactivity_opportunities.status IN ('suppressed','stale','expired')`, work.SessionID, o.Key, work.ID, common.JsonBind(evidence), p.Signature, status, o.Text, o.Reason, common.TimeBind(o.ExpiresAt), key, common.JsonBind(sources), common.JsonBind(connectorSources), common.JsonBind(p.CapabilityResearch), common.JsonBind(p.LocalResearch))
			if err != nil {
				return err
			}
			if common.Affected(tag) > 0 && status == "pending" {
				expiry := o.ExpiresAt
				when := tx.Rules.Proactivity.DeliveryTime(o, time.Now())
				if _, err := tx.ExecContext(ctx, `DELETE FROM deliveries WHERE delivery_id=?1 AND status='expired'`, key); err != nil {
					return err
				}
				if err := transaction.Enqueue(ctx, tx, key, "", work.ID, deliverydata.Delivery{SessionID: work.SessionID, Text: o.Text, ExpiresAt: &expiry}, "pending", when); err != nil {
					return err
				}
			}
		}
		selection.NextCheckAt = tx.Rules.Proactivity.NextCheck(p.ObservedAt, selection.NextCheckAt).UTC().Format(time.RFC3339Nano)
		decision := struct {
			proactivitydata.Proposal
			proactivitydata.Selection
		}{proposal, selection}
		packet, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE proactivity_checks SET decision_json=CASE WHEN i.mode='ideas' THEN decision_json ELSE ?2 END,
 reason=CASE WHEN i.mode='ideas' THEN reason ELSE ?3 END,packet_json=?4 FROM idea_schedules i
 WHERE proactivity_checks.work_id=?1 AND i.work_id=?1`, work.ID, common.JsonBind(decision), reason, string(packet)); err != nil {
			return err
		}
		return transaction.Terminalize(ctx, tx, work.ID, agent, "completed", "", "")
	}
	return s.ApplyWithMaintenanceAdmission(ctx, work, p.IdeaMaintenance, apply)
}
