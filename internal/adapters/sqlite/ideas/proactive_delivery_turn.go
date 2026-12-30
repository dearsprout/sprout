package ideas

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	deliverydata "github.com/dearsprout/sprout/internal/features/delivery/contract"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Claim one private turn. It shares the single background execution slot with
// Feed/Ideas and persists the exact packet before any model or gateway call.
func (s *IdeasStore) ClaimProactiveDelivery(ctx context.Context, now time.Time) (proactivitydata.DeliveryPacket, *proactivitydata.DeliveryDecision, error) {
	var packet proactivitydata.DeliveryPacket
	var decision *proactivitydata.DeliveryDecision
	err := s.Write(ctx, func(tx *common.Tx) error {
		var busy bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_work_items w JOIN work_executions e USING(work_id)
 WHERE w.kind IN `+common.ProactivityBlockers+` AND w.status='running' AND e.lease_expires_at>utc_now())
 OR EXISTS(SELECT 1 FROM proactivity_delivery_turns WHERE status IN ('pending','reviewed') AND lease_expires_at>utc_now())`).Scan(&busy); err != nil || busy {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT p.delivery_id FROM proactivity_opportunities p JOIN deliveries d USING(delivery_id)
 WHERE p.status='pending' AND d.status='pending' AND d.next_attempt_at<=?1 ORDER BY d.created_at,p.delivery_id LIMIT 16`, common.TimeBind(now.Truncate(time.Second)))
		if err != nil {
			return err
		}
		keys, err := common.CollectRows(rows, common.ScanScalar[string])
		if err != nil {
			return err
		}
		for _, key := range keys {
			var candidate proactivitydata.DeliveryPacket
			var original proactivitydata.Packet
			var outcomeKey string
			err := tx.QueryRowContext(ctx, `SELECT p.evidence_json->'evidenceApps',p.session_id,p.draft,p.expires_at,p.public_sources_json,p.connector_sources_json,p.capability_research_json,p.local_research_json,
 COALESCE(w.metadata_json->>'model',''),COALESCE((SELECT payload_json->'packet' FROM work_records WHERE work_id=e.work_id AND domain IN ('observation','ideas')),c.packet_json),p.opportunity_id,p.work_id
 FROM proactivity_opportunities p JOIN active_work_items w USING(work_id) JOIN work_executions e USING(work_id)
 LEFT JOIN proactivity_checks c ON c.work_id=p.work_id WHERE p.delivery_id=?1`, key).
				Scan(common.JsonInto(&candidate.EvidenceApps), &candidate.SessionID, &candidate.Draft, common.TimeInto(&candidate.ExpiresAt), common.JsonInto(&candidate.PublicSources), common.JsonInto(&candidate.ConnectorSources), common.JsonInto(&candidate.CapabilityResearch), common.JsonInto(&candidate.LocalResearch), &candidate.Model, common.JsonInto(&original), &outcomeKey, &candidate.WorkID)
			if err != nil {
				return err
			}
			transaction.NormalizeDeliverySources(&candidate)
			candidate.Key, candidate.OriginalEpoch = key, original.ResearchEpoch
			if err := tx.QueryRowContext(ctx, `SELECT payload_json,job_id FROM deliveries WHERE delivery_id=?1 AND status='pending'`, key).Scan(common.JsonInto(&candidate.OutboxPayload), &candidate.OutboxJobID); err != nil {
				return err
			}
			payload, err := deliverydata.DecodeDelivery(candidate.OutboxPayload)
			if err != nil || payload.SessionID != candidate.SessionID || payload.Text != candidate.Draft {
				if err := transaction.InvalidateDeliveryTurn(ctx, tx, key, "stale", now); err != nil {
					return err
				}
				continue
			}
			settings, err := transaction.DeliverySettings(ctx, tx, []string{candidate.SessionID})
			if err != nil {
				return err
			}
			pref, ok := settings[candidate.SessionID]
			if !ok || !pref.Followups {
				if err := transaction.InvalidateDeliveryTurn(ctx, tx, key, "stale", now); err != nil {
					return err
				}
				continue
			}
			if deliverydata.Quiet(pref, now) {
				if _, err := tx.ExecContext(ctx, `UPDATE deliveries SET next_attempt_at=?2 WHERE delivery_id=?1`, key, common.TimeBind(now.Add(deliverydata.RecheckInterval).Truncate(time.Second))); err != nil {
					return err
				}
				continue
			}
			candidate.Context, err = transaction.BackgroundPacket(ctx, tx, candidate.SessionID, now, true, candidate.ConnectorSources)
			if err != nil {
				return err
			}
			if candidate.LocalResearch != nil && candidate.Context.LocalResearch != nil {
				candidate.Context.LocalResearch.Searches = append([]proactivitydata.LocalSearch{}, candidate.LocalResearch.Searches...)
			}
			valid, err := transaction.DeliveryTurnSourcesCurrent(ctx, tx, candidate, now)
			if err != nil {
				return err
			}
			if !valid {
				if err := transaction.InvalidateDeliveryTurn(ctx, tx, key, "stale", now); err != nil {
					return err
				}
				continue
			}
			// The candidate itself is not evidence of prior delivery.
			for i := len(candidate.Context.History) - 1; i >= 0; i-- {
				if candidate.Context.History[i].Key == outcomeKey {
					candidate.Context.History = append(candidate.Context.History[:i], candidate.Context.History[i+1:]...)
				}
			}
			var stored proactivitydata.DeliveryPacket
			var previousDecision []byte
			var status string
			var attempts int
			err = tx.QueryRowContext(ctx, `SELECT packet_json,decision_json,status,attempt_count FROM proactivity_delivery_turns WHERE delivery_id=?1`, key).Scan(common.JsonInto(&stored), &previousDecision, &status, &attempts)
			if err == nil {
				if status != "pending" && status != "reviewed" {
					continue
				}
				if proactivitydata.Digest(stored.EvidenceApps) != proactivitydata.Digest(candidate.EvidenceApps) || stored.OutboxJobID != candidate.OutboxJobID || proactivitydata.Digest(stored.OutboxPayload) != proactivitydata.Digest(candidate.OutboxPayload) || stored.SessionID != candidate.SessionID || stored.WorkID != candidate.WorkID || stored.Draft != candidate.Draft || stored.Context.Signature != candidate.Context.Signature || stored.OriginalEpoch != candidate.OriginalEpoch || proactivitydata.Digest(stored.LocalResearch) != proactivitydata.Digest(candidate.LocalResearch) || proactivitydata.Digest(stored.CapabilityResearch) != proactivitydata.Digest(candidate.CapabilityResearch) || proactivitydata.Digest(stored.PublicSources) != proactivitydata.Digest(candidate.PublicSources) || proactivitydata.Digest(stored.ConnectorSources) != proactivitydata.Digest(candidate.ConnectorSources) {
					if err := transaction.InvalidateDeliveryTurn(ctx, tx, key, "stale", now); err != nil {
						return err
					}
					continue
				}
				if len(previousDecision) > 0 {
					decision = &proactivitydata.DeliveryDecision{}
					if json.Unmarshal(previousDecision, decision) != nil || decision.Validate() != nil {
						return recorderr.ErrInvalid
					}
				}
				if attempts >= 3 && decision == nil {
					if err := transaction.InvalidateDeliveryTurn(ctx, tx, key, "failed", now); err != nil {
						return err
					}
					continue
				}
				candidate = stored
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			candidate.Token = recorderr.NewID()
			if attempts < 3 {
				attempts++
			}
			raw, err := json.Marshal(candidate)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO proactivity_delivery_turns(delivery_id,session_id,lease_token,lease_expires_at,packet_json,status,attempt_count)
 VALUES(?1,?2,?3,(strftime('%Y-%m-%d %H:%M:%f', 'now', '+120 seconds') || '000000+00:00'),?4,'pending',?5)
 ON CONFLICT(delivery_id) DO UPDATE SET lease_token=excluded.lease_token,lease_expires_at=excluded.lease_expires_at,packet_json=excluded.packet_json,attempt_count=excluded.attempt_count,updated_at=utc_now()`, key, candidate.SessionID, candidate.Token, string(raw), attempts)
			if err != nil {
				return err
			}
			packet = candidate
			return nil
		}
		return nil
	})
	return packet, decision, err
}

func (s *IdeasStore) RejectDelivery(settle context.Context, packet proactivitydata.DeliveryPacket, permanent bool) error {
	return s.Write(settle, func(tx *common.Tx) error {
		var attempts int
		if err := tx.QueryRowContext(settle, `SELECT attempt_count FROM proactivity_delivery_turns WHERE delivery_id=?1 AND lease_token=?2 AND status IN ('pending','reviewed')`, packet.Key, packet.Token).Scan(&attempts); errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		if permanent || attempts >= 3 {
			return transaction.InvalidateDeliveryTurn(settle, tx, packet.Key, "failed", time.Now())
		}
		if _, err := tx.ExecContext(settle, `UPDATE proactivity_delivery_turns SET lease_expires_at=utc_now(),updated_at=utc_now() WHERE delivery_id=?1 AND lease_token=?2`, packet.Key, packet.Token); err != nil {
			return err
		}
		_, err := tx.ExecContext(settle, `UPDATE deliveries SET next_attempt_at=?2 WHERE delivery_id=?1 AND status='pending'`, packet.Key, common.TimeBind(time.Now().Add(deliverydata.RetryInterval).Truncate(time.Second)))
		return err
	})
}

func (s *IdeasStore) SaveDelivery(ctx context.Context, packet proactivitydata.DeliveryPacket, value proactivitydata.DeliveryDecision) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		tag, err := tx.ExecContext(ctx, `UPDATE proactivity_delivery_turns SET decision_json=?3,status='reviewed',updated_at=utc_now() WHERE delivery_id=?1 AND lease_token=?2 AND lease_expires_at>utc_now() AND status='pending'`, packet.Key, packet.Token, string(raw))
		if err == nil && common.Affected(tag) == 0 {
			return job.ErrLease
		}
		return err
	})
}

func (s *IdeasStore) CommitDelivery(ctx context.Context, packet proactivitydata.DeliveryPacket, decision proactivitydata.DeliveryDecision) error {
	ctx = context.WithValue(ctx, transaction.DeliveryTurnProofKey{}, transaction.DeliveryTurnProof{Packet: packet, Decision: decision})
	return s.Write(ctx, func(tx *common.Tx) error {
		valid, err := transaction.ValidateProactiveDeliveryTurn(ctx, tx, packet.Key, packet.SessionID, time.Now())
		if err != nil || !valid {
			return err
		}
		if !decision.Send {
			return transaction.InvalidateDeliveryTurn(ctx, tx, packet.Key, "suppressed", time.Now())
		}
		if err := deliveryOutboxSnapshotCurrent(ctx, tx, packet); err != nil {
			if errors.Is(err, recorderr.ErrConflict) {
				return transaction.InvalidateDeliveryTurn(ctx, tx, packet.Key, "stale", time.Now())
			}
			return err
		}
		var item deliverydata.PendingDelivery
		err = tx.QueryRowContext(ctx, `SELECT delivery_id,job_id,payload_json,unixepoch(substr(created_at,1,19)) FROM deliveries WHERE delivery_id=?1 AND status='pending' `, packet.Key).Scan(&item.Key, &item.JobID, &item.Raw, &item.Created)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		payload, err := deliverydata.DecodeDelivery(item.Raw)
		if err != nil {
			return err
		}
		originalPayload := append([]byte(nil), item.Raw...)
		payload.Text = decision.Text
		item.Raw, err = json.Marshal(payload)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE deliveries SET payload_json=?2 WHERE delivery_id=?1`, packet.Key, string(item.Raw)); err != nil {
			return err
		}
		sent, err := transaction.DispatchDeliveries(ctx, tx, time.Now(), []deliverydata.PendingDelivery{item}, 1)
		if err != nil {
			return err
		}
		if sent == 1 {
			_, err = tx.ExecContext(ctx, `UPDATE proactivity_delivery_turns SET status='delivered',lease_expires_at=utc_now(),updated_at=utc_now() WHERE delivery_id=?1 AND lease_token=?2`, packet.Key, packet.Token)
		} else {
			// Quiet hours or another delivery deferral may be reached during
			// model work. Preserve the original snapshot for the next claim;
			// the separately saved decision already holds the reviewed rewrite.
			if _, err = tx.ExecContext(ctx, `UPDATE deliveries SET payload_json=?2 WHERE delivery_id=?1 AND status='pending'`, packet.Key, string(originalPayload)); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `UPDATE proactivity_delivery_turns SET lease_expires_at=utc_now(),updated_at=utc_now() WHERE delivery_id=?1 AND lease_token=?2`, packet.Key, packet.Token)
		}
		return err
	})
}

func (s *IdeasStore) CheckDeliveryLease(ctx context.Context, packet proactivitydata.DeliveryPacket) error {
	// Read all authorization sources in one short reserved transaction so a
	// concurrent writer cannot change them mid-check. No network call occurs here.
	return s.Transaction(ctx, nil, func(raw *common.Tx) error {
		tx := raw
		var owns bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM proactivity_delivery_turns t JOIN proactivity_opportunities p USING(delivery_id)
 JOIN deliveries d USING(delivery_id)
 WHERE t.delivery_id=?1 AND t.session_id=?2 AND p.session_id=?2 AND t.lease_token=?3 AND t.lease_expires_at>utc_now()
 AND t.status IN ('pending','reviewed') AND p.status='pending' AND d.status='pending' AND p.work_id=?4 AND p.draft=?5)`, packet.Key, packet.SessionID, packet.Token, packet.WorkID, packet.Draft).Scan(&owns); err != nil {
			return err
		}
		if !owns {
			return job.ErrLease
		}
		if err := deliveryOutboxSnapshotCurrent(ctx, tx, packet); err != nil {
			return err
		}
		valid, err := transaction.DeliveryTurnSourcesCurrent(ctx, tx, packet, time.Now())
		if err != nil {
			return err
		}
		if !valid {
			return recorderr.ErrConflict
		}
		current, err := transaction.BackgroundPacket(ctx, tx, packet.SessionID, time.Now(), true, packet.ConnectorSources)
		if err != nil {
			return err
		}
		if current.Signature != packet.Context.Signature {
			return recorderr.ErrConflict
		}
		return nil
	})
}

// Compare the full persisted payload, including route and expiry, before any
// rewrite. JSONB equality survives storage formatting without losing fields.
func deliveryOutboxSnapshotCurrent(ctx context.Context, tx *common.Tx, packet proactivitydata.DeliveryPacket) error {
	if len(packet.OutboxPayload) == 0 {
		return recorderr.ErrConflict
	}
	var matches bool
	if err := tx.QueryRowContext(ctx, `SELECT status='pending' AND job_id=?2 AND payload_json=?3 FROM deliveries WHERE delivery_id=?1 `, packet.Key, packet.OutboxJobID, string(packet.OutboxPayload)).Scan(&matches); errors.Is(err, sql.ErrNoRows) {
		return recorderr.ErrConflict
	} else if err != nil {
		return err
	}
	if !matches {
		return recorderr.ErrConflict
	}
	return nil
}
