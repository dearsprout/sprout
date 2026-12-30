package ideas

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	deliverydata "github.com/dearsprout/sprout/internal/features/delivery/contract"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func connectorOwner(sources []proactivitydata.ConnectorSource) string {
	if len(sources) > 0 {
		return sources[0].SessionID
	}
	return ""
}

func (s *IdeasStore) SetResearchPlans(plans []string) {
	s.ContextMu.Lock()
	defer s.ContextMu.Unlock()
	s.ResearchPlans = slices.Clone(plans)
}

func (s *IdeasStore) CheckConnectorBindings(checkCtx context.Context, plans []string, sources []proactivitydata.ConnectorSource) error {
	return s.Transaction(checkCtx, nil, func(tx *common.Tx) error {
		current, err := transaction.ConnectorResearchSourcesCurrent(checkCtx, tx, sources[0].SessionID, plans, sources, time.Now())
		if err != nil {
			return err
		}
		if !current {
			return connectorcontract.ErrPermissionDenied
		}
		return nil
	})
}

func (s *IdeasStore) CheckObservationOwner(ctx context.Context, p proactivitydata.Packet) error {
	var eligible bool
	if err := s.Pool.QueryRowContext(ctx, `SELECT p.is_primary AND a.archived_at IS NULL AND p.settings_json->'followups'='true' AND p.research_generation=?2
 FROM active_session_settings p JOIN active_sessions a USING(session_id) WHERE session_id=?1`, p.SessionID, p.ResearchEpoch).Scan(&eligible); err != nil {
		return err
	}
	if p.ResearchEpoch <= 0 || !eligible {
		telemetry.Logger(ctx).InfoContext(ctx, proactivitydata.EvidenceChangeEvent, "reason", "session_or_permission_changed")
		return connectorcontract.ErrPermissionDenied
	}
	return nil
}

func (s *IdeasStore) CheckObservationLease(ctx context.Context, work workdata.Work, p proactivitydata.Packet) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		return localPacketCurrent(ctx, tx, work, p)
	})
}

func (s *IdeasStore) DueResearch(ctx context.Context, now time.Time) ([]proactivitydata.PendingResearch, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT d.delivery_id,d.job_id,d.payload_json,unixepoch(substr(d.created_at,1,19)),p.connector_sources_json
 FROM deliveries d JOIN proactivity_opportunities p USING(delivery_id)
 WHERE d.status='pending' AND p.status='pending' AND d.next_attempt_at<=?1 AND p.connector_sources_json<>'[]'
 ORDER BY d.created_at,d.delivery_id LIMIT 16`, common.TimeBind(now.Truncate(time.Second)))
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (proactivitydata.PendingResearch, error) {
		var p proactivitydata.PendingResearch
		err := row.Scan(&p.Key, &p.JobID, &p.Raw, &p.Created, common.JsonInto(&p.Sources))
		return p, err
	})
}

func (s *IdeasStore) ExpireResearch(ctx context.Context, item proactivitydata.PendingResearch) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		tag, err := tx.ExecContext(ctx, `UPDATE proactivity_opportunities SET status='stale' WHERE delivery_id=?1 AND status='pending' AND connector_sources_json=?2`, item.Key, common.JsonBind(item.Sources))
		if err != nil || common.Affected(tag) == 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE deliveries SET status='expired',last_error='connector source authorization changed',updated_at=?2 WHERE delivery_id=?1 AND status='pending'`, item.Key, common.TimeBind(time.Now().Truncate(time.Second)))
		return err
	})
}

func (s *IdeasStore) DeferResearch(ctx context.Context, key string, next time.Time) error {
	_, err := s.Pool.ExecContext(ctx, `UPDATE deliveries SET next_attempt_at=?2 WHERE delivery_id=?1 AND status='pending'`, key, common.TimeBind(next.Truncate(time.Second)))
	return err
}

func (s *IdeasStore) DispatchResearch(fresh context.Context, item proactivitydata.PendingResearch) error {
	return s.Write(fresh, func(tx *common.Tx) error {
		// Another worker may have replaced an expired draft while we were
		// checking authorization. Send only the exact snapshot we checked.
		var current deliverydata.PendingDelivery
		var sources []proactivitydata.ConnectorSource
		err := tx.QueryRowContext(fresh, `SELECT d.delivery_id,d.job_id,d.payload_json,unixepoch(substr(d.created_at,1,19)),p.connector_sources_json
 FROM deliveries d JOIN proactivity_opportunities p USING(delivery_id)
 WHERE d.delivery_id=?1 AND d.status='pending' AND p.status='pending' `, item.Key).
			Scan(&current.Key, &current.JobID, &current.Raw, &current.Created, common.JsonInto(&sources))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if proactivitydata.Digest(current) != proactivitydata.Digest(deliverydata.PendingDelivery{Key: item.Key, JobID: item.JobID, Raw: item.Raw, Created: item.Created}) || proactivitydata.Digest(sources) != proactivitydata.Digest(item.Sources) {
			return nil
		}
		_, err = transaction.DispatchDeliveries(fresh, tx, time.Now(), []deliverydata.PendingDelivery{current}, 1)
		return err
	})
}
