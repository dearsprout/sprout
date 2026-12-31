package ideas

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

// Only own, visible, non-deleted messages become background evidence. A fork's
// inherited prefix never silently authorizes work in the source conversation.
func ProactivePacket(ctx context.Context, tx *common.Tx, sessionID string, at time.Time) (proactivitydata.Packet, error) {
	return transaction.BackgroundPacket(ctx, tx, sessionID, at, true)
}

func (s *IdeasStore) TickProactivity(ctx context.Context, candidates []string) error {
	return s.TickProactivityAt(ctx, candidates, time.Now())
}

// Only completed observations and model failures affect the streak. Evidence
// invalidations and cancellations neither extend the delay nor reset it.
func failureHistory(ctx context.Context, tx *common.Tx, sessionID string, facts *proactivitydata.ScheduleFacts) error {
	rows, err := tx.QueryContext(ctx, `SELECT status,terminalized_at FROM active_work_items
 WHERE session_id=?1 AND kind IN `+common.ObservationKinds+` AND terminalized_at IS NOT NULL
 AND ((status='completed' AND COALESCE(terminal_detail,'')<>'opportunities_ready') OR (status='failed' AND terminal_reason IN (SELECT value FROM json_each(?2))))
 ORDER BY terminalized_at DESC, rowid DESC LIMIT ?3`, sessionID,
		common.JsonArray(tx.Rules.Proactivity.ModelFailureReasons()), proactivitydata.ModelBackoffLimit)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var state string
		var at time.Time
		if err := rows.Scan(&state, common.TimeInto(&at)); err != nil {
			return err
		}
		if state == "completed" {
			break
		}
		if facts.Failures == 0 {
			facts.LastFailure = at
		}
		facts.Failures++
	}
	return rows.Err()
}

func (s *IdeasStore) TickProactivityAt(ctx context.Context, candidates []string, at time.Time) error {
	return s.admitObservation(ctx, candidates, at, proactivitydata.WorkKind)
}

func (s *IdeasStore) TickIdeasAt(ctx context.Context, candidates []string, at time.Time) error {
	return s.admitObservation(ctx, candidates, at, ideasdata.WorkKind)
}

func (s *IdeasStore) admitObservation(ctx context.Context, candidates []string, at time.Time, kind string) error {
	if len(candidates) == 0 && kind != ideasdata.WorkKind {
		return nil
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		zone, err := transaction.ReadUserTimeZone(tx.QueryRowContext(ctx, transaction.UserTimeZoneQuery))
		if err != nil {
			return err
		}
		location, err := time.LoadLocation(zone.TimeZone)
		if err != nil {
			return err
		}
		local := at.In(location)
		if kind == ideasdata.WorkKind {
			if _, err := tx.ExecContext(ctx, `UPDATE ideas SET is_active=false,retired_at=utc_now()
 WHERE is_active AND julianday(detail_json->>'expiresAt')<=julianday('now')`); err != nil {
				return err
			}
		}
		if len(candidates) == 0 {
			return nil
		}
		var sessionID string
		err = tx.QueryRowContext(ctx, transaction.FeedPrimaryQuery+` AND settings_json->'followups'='true'`).Scan(&sessionID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var facts proactivitydata.ScheduleFacts
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_work_items WHERE (session_id=?1 AND kind IN `+common.SessionReviewBlockers+` OR kind IN `+common.ProactivityBlockers+`) AND status IN ('queued','running'))
 OR EXISTS(SELECT 1 FROM proactivity_delivery_turns WHERE status IN ('pending','reviewed') AND lease_expires_at>utc_now()), (SELECT max(checked_at) FROM proactivity_checks)`, sessionID).Scan(&facts.Busy, common.TimeInto(&facts.LastCheck))
		if err != nil {
			return err
		}
		if err := failureHistory(ctx, tx, sessionID, &facts); err != nil {
			return err
		}
		if !tx.Rules.Proactivity.Gate(facts, local).Admit {
			return nil
		}
		var state ideasdata.ScheduleFacts
		err = tx.QueryRowContext(ctx, `SELECT coalesce(max(last_success_date),''),coalesce(max(is_pending) FILTER(WHERE session_id=?1),0) FROM idea_schedules`, sessionID).Scan(&state.LastDay, &state.Pending)
		if err != nil {
			return err
		}
		// A new local day also permits a silent scene pass. Skip collecting
		// a second copy of the conversation and app directory on every tick.
		if kind == ideasdata.WorkKind && !tx.Rules.Ideas.Daily(state, local).Admit {
			return nil
		}
		p, err := ProactivePacket(ctx, tx, sessionID, at)
		if err != nil {
			return err
		}
		var prior proactivitydata.Packet
		var retry bool
		var nextCheckAt string
		err = tx.QueryRowContext(ctx, `SELECT c.packet_json, coalesce(c.decision_json->>'nextCheckAt',''), i.mode<>'ideas' AND w.status='failed' AND COALESCE(w.terminal_reason,'') IN (SELECT value FROM json_each(?2))
 FROM proactivity_checks c JOIN idea_schedules i USING(session_id,work_id) JOIN active_work_items w ON w.work_id=c.work_id AND w.session_id=c.session_id
 WHERE c.session_id=?1`, sessionID, common.JsonArray(tx.Rules.Proactivity.UnfinishedReasons())).Scan(common.JsonInto(&prior), &nextCheckAt, &retry)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		p.Evaluation = prior.Evaluation
		if p.Evaluation == nil {
			p.Evaluation = &proactivitydata.Evaluation{}
		}
		verified := map[string]time.Time{}
		if prior.ConnectorResolution != nil {
			for _, source := range p.ConnectorSources {
				var t time.Time
				err := tx.QueryRowContext(ctx, `SELECT verified_at FROM connector_research_sources WHERE source_id=?1 AND session_id=?2 AND research_generation=?3`, source.ID, p.SessionID, p.ResearchEpoch).Scan(common.TimeInto(&t))
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				verified[source.ID] = t
			}
		}
		decision := tx.Rules.Proactivity.Observe(proactivitydata.ObservationFacts{Current: p, Previous: prior, Verified: verified, Retry: retry, LastCheck: facts.LastCheck, NextCheckAt: nextCheckAt}, at)
		if kind == proactivitydata.WorkKind && !decision.Admit || kind == ideasdata.WorkKind && !decision.CanCatchUp {
			return nil
		}
		state.Changed = decision.Changed
		p.NewFacts, p.CheckDue = decision.Changed, decision.Due
		daily := tx.Rules.Ideas.Daily(state, local)
		if kind == ideasdata.WorkKind {
			decision.Decision = daily
		}
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		var work workdata.Work
		err = transaction.Submit(ctx, tx, workdata.Submission{ID: recorderr.NewID(), SessionID: sessionID, Kind: kind,
			Text: "Prepare grounded background opportunities", ModelRequest: &workdata.ModelRequest{Candidates: candidates}}, &work)
		if err != nil {
			return err
		}
		day := ""
		if daily.Admit {
			day = local.Format(time.DateOnly)
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO idea_schedules(session_id,admitted_date,work_id,mode)
 VALUES(?1,?2,?3,?4) ON CONFLICT(session_id) DO UPDATE SET admitted_date=excluded.admitted_date,work_id=excluded.work_id,
 mode=excluded.mode`, sessionID, day, work.ID, kind); err != nil {
			return err
		}
		telemetry.Logger(ctx).InfoContext(ctx, "background observation admitted", "kind", kind, "reason", decision.Reason, "work_id", work.ID)
		_, err = tx.ExecContext(ctx, `INSERT INTO proactivity_checks(session_id,context_sha256,work_id,checked_at,packet_json)
   VALUES(?1,?2,?3,?4,?5) ON CONFLICT(session_id) DO UPDATE SET context_sha256=excluded.context_sha256,
   work_id=excluded.work_id,checked_at=excluded.checked_at,packet_json=excluded.packet_json`, sessionID, p.Signature, work.ID, common.TimeBind(at), string(raw))
		return err
	})
}

func (s *IdeasStore) ProactivePacket(ctx context.Context, work workdata.Work) (proactivitydata.Packet, error) {
	var p proactivitydata.Packet
	var raw []byte
	err := s.Pool.QueryRowContext(ctx, `SELECT packet_json FROM proactivity_checks WHERE session_id=?1 AND work_id=?2`, work.SessionID, work.ID).Scan(&raw)
	if err != nil {
		return p, transaction.Missing(err)
	}
	err = json.Unmarshal(raw, &p)
	if err == nil && (p.SessionID != work.SessionID || p.LocalResearch == nil || !p.LocalResearch.Valid(work.SessionID) || p.LocalResearch.Maintenance || p.ResearchEpoch < 1) {
		return p, recorderr.ErrInvalid
	}
	return p, err
}

// ResearchContext also protects existing signal, connector and explicitly
// scheduled checks. A retry keeps the packet originally used for judgment.
func (s *IdeasStore) ResearchContext(ctx context.Context, work workdata.Work) (proactivitydata.Packet, error) {
	var p proactivitydata.Packet
	err := s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		var raw []byte
		err := tx.QueryRowContext(ctx, `SELECT packet_json FROM research_contexts WHERE work_id=?1 AND session_id=?2`, work.ID, work.SessionID).Scan(&raw)
		if err == nil {
			if json.Unmarshal(raw, &p) != nil || !transaction.ScopedResearchPacketValid(p, work.SessionID) {
				return recorderr.ErrInvalid
			}
			return nil
		}
		if errors.Is(err, sql.ErrNoRows) {
			return recorderr.ErrInvalid
		}
		return err
	})
	return p, err
}
