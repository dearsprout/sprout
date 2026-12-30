package transaction

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type DeliveryTurnProof struct {
	Packet   proactivitydata.DeliveryPacket
	Decision proactivitydata.DeliveryDecision
}

type DeliveryTurnProofKey struct{}

func DeliveryTurnSourcesCurrent(ctx context.Context, tx *common.Tx, packet proactivitydata.DeliveryPacket, now time.Time) (bool, error) {
	var epoch int64
	var primary bool
	err := tx.QueryRowContext(ctx, `SELECT research_generation,is_primary AND settings_json->'followups'='true' AND a.archived_at IS NULL
 FROM active_session_settings p JOIN active_sessions a USING(session_id) WHERE session_id=?1`, packet.SessionID).Scan(&epoch, &primary)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !packet.Context.AppCitationsValid(packet.EvidenceApps) || !primary || packet.OriginalEpoch <= 0 || epoch != packet.OriginalEpoch || !packet.ExpiresAt.After(now) || !proactivitydata.SourcesCurrent(packet.PublicSources, now) || packet.Context.UserContext != nil && packet.Context.UserContext.Unavailable {
		return false, nil
	}
	for _, local := range []*proactivitydata.LocalResearch{packet.LocalResearch, packet.Context.LocalResearch} {
		if err := LocalResearchCurrent(ctx, tx, packet.SessionID, local); err != nil {
			if errors.Is(err, recorderr.ErrConflict) || errors.Is(err, recorderr.ErrInvalid) {
				return false, nil
			}
			return false, err
		}
	}
	if err := TransactionCapabilityResearchCurrent(ctx, tx, packet.SessionID, packet.CapabilityResearch); err != nil {
		if errors.Is(err, skills.ErrUnavailable) || errors.Is(err, recorderr.ErrConflict) {
			return false, nil
		}
		return false, err
	}
	return ConnectorResearchSourcesCurrent(ctx, tx, packet.SessionID, common.TransactionResearchPlans(tx), packet.ConnectorSources, now)
}

func InvalidateDeliveryTurn(ctx context.Context, tx *common.Tx, key, status string, now time.Time) error {
	opportunity := status
	if status == "failed" {
		opportunity = "stale"
	}
	if _, err := tx.ExecContext(ctx, `UPDATE proactivity_opportunities SET status=?2 WHERE delivery_id=?1 AND status='pending'`, key, opportunity); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE deliveries SET status='expired',last_error=?2,updated_at=?3 WHERE delivery_id=?1 AND status='pending'`, key, "final delivery "+status, common.TimeBind(now.Truncate(time.Second))); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE proactivity_delivery_turns SET status=?2,lease_expires_at=utc_now(),updated_at=utc_now() WHERE delivery_id=?1 AND status NOT IN ('delivered','suppressed')`, key, status)
	return err
}

func ValidateProactiveDeliveryTurn(ctx context.Context, tx *common.Tx, key, sessionID string, now time.Time) (bool, error) {
	proof, ok := ctx.Value(DeliveryTurnProofKey{}).(DeliveryTurnProof)
	if !ok || proof.Packet.Key != key || proof.Packet.SessionID != sessionID {
		return false, nil
	}
	packet := proof.Packet
	var stored proactivitydata.DeliveryPacket
	var decision proactivitydata.DeliveryDecision
	var status string
	var candidate proactivitydata.DeliveryPacket
	err := tx.QueryRowContext(ctx, `SELECT p.evidence_json->'evidenceApps',t.packet_json,t.decision_json,p.draft,p.status,p.work_id,p.expires_at,p.public_sources_json,p.connector_sources_json,p.capability_research_json,p.local_research_json
 FROM proactivity_delivery_turns t JOIN proactivity_opportunities p USING(delivery_id)
 WHERE t.delivery_id=?1 AND t.session_id=?2 AND p.session_id=?2 AND t.lease_token=?3 AND t.status='reviewed' AND t.lease_expires_at>utc_now()`, key, sessionID, packet.Token).Scan(common.JsonInto(&candidate.EvidenceApps), common.JsonInto(&stored), common.JsonInto(&decision), &candidate.Draft, &status, &candidate.WorkID, common.TimeInto(&candidate.ExpiresAt), common.JsonInto(&candidate.PublicSources), common.JsonInto(&candidate.ConnectorSources), common.JsonInto(&candidate.CapabilityResearch), common.JsonInto(&candidate.LocalResearch))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	NormalizeDeliverySources(&candidate)
	if proactivitydata.Digest(candidate.EvidenceApps) != proactivitydata.Digest(packet.EvidenceApps) || status != "pending" || candidate.Draft != packet.Draft || candidate.WorkID != packet.WorkID || !candidate.ExpiresAt.Equal(packet.ExpiresAt) || proactivitydata.Digest(candidate.PublicSources) != proactivitydata.Digest(packet.PublicSources) || proactivitydata.Digest(candidate.ConnectorSources) != proactivitydata.Digest(packet.ConnectorSources) || proactivitydata.Digest(candidate.CapabilityResearch) != proactivitydata.Digest(packet.CapabilityResearch) || proactivitydata.Digest(candidate.LocalResearch) != proactivitydata.Digest(packet.LocalResearch) || proactivitydata.Digest(stored) != proactivitydata.Digest(packet) || decision != proof.Decision {
		return false, nil
	}
	valid, err := DeliveryTurnSourcesCurrent(ctx, tx, packet, now)
	if err != nil {
		return false, err
	}
	current, err := BackgroundPacket(ctx, tx, sessionID, now, true, packet.ConnectorSources)
	if err != nil {
		return false, err
	}
	if !valid || current.Signature != packet.Context.Signature {
		return false, InvalidateDeliveryTurn(ctx, tx, key, "stale", now)
	}
	return proactivitydata.ConnectorResearchProven(ctx, packet.ConnectorSources) && proactivitydata.PublicResearchProven(ctx, packet.SessionID, packet.PublicSources), nil
}

func hasDeliveryTurnProof(ctx context.Context, key string) bool {
	if !strings.HasPrefix(key, "proactive:") {
		return true
	}
	proof, ok := ctx.Value(DeliveryTurnProofKey{}).(DeliveryTurnProof)
	return ok && proof.Packet.Key == key
}

func NormalizeDeliverySources(p *proactivitydata.DeliveryPacket) {
	// JSON omitempty stores empty source lists as absent. Keep read/recovery
	// identities equal rather than rejecting a source-free durable snapshot.
	if len(p.PublicSources) == 0 {
		p.PublicSources = nil
	}
	if len(p.ConnectorSources) == 0 {
		p.ConnectorSources = nil
	}
}
