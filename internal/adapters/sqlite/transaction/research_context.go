package transaction

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// A changed conversation/goal invalidates the old draft. The next observation
// can prepare a new opportunity; stale text is never sent after quiet hours.
func ValidateProactiveDelivery(ctx context.Context, tx *common.Tx, key, sessionID string, now time.Time) (bool, error) {
	if strings.HasPrefix(key, "proactive:") {
		return ValidateProactiveDeliveryTurn(ctx, tx, key, sessionID, now)
	}
	return true, nil
}

func ResearchContextCurrent(ctx context.Context, tx *common.Tx, work workdata.Work) (bool, string, error) {
	var signature string
	var saved proactivitydata.Packet
	err := tx.QueryRowContext(ctx, `SELECT context_sha256,packet_json FROM research_contexts WHERE work_id=?1 AND session_id=?2`, work.ID, work.SessionID).Scan(&signature, common.JsonInto(&saved))
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	if !ScopedResearchPacketValid(saved, work.SessionID) {
		return false, "", recorderr.ErrInvalid
	}
	if err := LocalResearchCurrent(ctx, tx, work.SessionID, saved.LocalResearch); err != nil {
		if errors.Is(err, recorderr.ErrConflict) || errors.Is(err, recorderr.ErrInvalid) {
			return false, signature, nil
		}
		return false, signature, err
	}
	p, err := ScopedResearchPacket(ctx, tx, work.SessionID, time.Now())
	current := p.Signature == signature && (p.UserContext == nil || !p.UserContext.Unavailable)
	if err == nil && current && work.ConnectorFollowup() {
		bound, current, err := ScheduledReadSignature(ctx, tx, work.SessionID, work.ID, signature)
		return current, bound, err
	}
	return current, signature, err
}

func validateResearchDelivery(ctx context.Context, tx *common.Tx, key, sessionID string, now time.Time) (bool, error) {
	var signature string
	err := tx.QueryRowContext(ctx, `SELECT verification_key FROM research_delivery_contexts WHERE delivery_id=?1 AND session_id=?2`, key, sessionID).Scan(&signature)
	if errors.Is(err, sql.ErrNoRows) {
		var research bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM deliveries d
   LEFT JOIN job_runs j ON j.job_run_id=d.source_run_id
   JOIN active_work_items w ON w.work_id=COALESCE(j.request_id,d.source_run_id)
   WHERE d.delivery_id=?1 AND w.kind='research')`, key).Scan(&research)
		if err != nil {
			return false, err
		}
		if !research && !strings.HasPrefix(key, "research:") {
			return true, nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE deliveries SET status='expired',last_error='research has no verified context',updated_at=?2 WHERE delivery_id=?1`, key, common.TimeBind(now.Truncate(time.Second)))
		return false, err
	}
	if err != nil {
		return false, err
	}
	p, err := ScopedResearchPacket(ctx, tx, sessionID, now)
	if err != nil {
		return false, err
	}
	if strings.HasPrefix(signature, scheduledReadPrefix) {
		var work string
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(r.request_id,d.source_run_id) FROM deliveries d LEFT JOIN job_runs r ON r.job_run_id=d.source_run_id AND r.job_id=d.job_id WHERE d.delivery_id=?", key).Scan(&work); err != nil {
			return false, err
		}
		proofs, _ := ctx.Value(proactivitydata.ConnectorResearchProofKey{}).(map[string]proactivitydata.ConnectorResearchProof)
		if _, checked := proofs[(proactivitydata.ScheduledReads{WorkID: work}).Key()]; !checked {
			return false, nil
		}
		bound, current, err := ScheduledReadSignature(ctx, tx, sessionID, work, p.Signature)
		if err != nil {
			return false, err
		}
		if current {
			p.Signature = bound
		}
	}
	if p.Signature == signature && (p.UserContext == nil || !p.UserContext.Unavailable) {
		return true, nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE deliveries SET status='expired',last_error='context changed before delivery',updated_at=?2
 WHERE delivery_id=?1`, key, common.TimeBind(now.Truncate(time.Second)))
	return false, err
}

// Bind newly admitted research before any result can be restored from a checkpoint.
func captureResearchContext(ctx context.Context, tx *common.Tx, work workdata.Work) error {
	p, err := ScopedResearchPacket(ctx, tx, work.SessionID, time.Now())
	if err != nil {
		return err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO research_contexts(work_id,session_id,context_sha256,packet_json) VALUES(?1,?2,?3,?4) ON CONFLICT DO NOTHING`, work.ID, work.SessionID, p.Signature, string(raw))
	return err
}

func ScopedResearchPacketValid(p proactivitydata.Packet, session string) bool {
	return p.SessionID == session && p.Signature != "" && !p.ObservedAt.IsZero() && p.LocalResearch != nil && p.LocalResearch.Valid(session) && !p.LocalResearch.Maintenance && p.ResearchEpoch == 0 && len(p.ConnectorSources) == 0 && len(p.ConnectorDefinitions) == 0 && p.ConnectorResolution == nil && p.CapabilityResearch == nil && p.Research == nil
}
