package ideas

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

// SearchProactiveLocal reads only native session rows; fork-visible prefixes are
// deliberately absent. The statement and transaction are both tightly bounded.
func (s *IdeasStore) SearchProactiveLocal(ctx context.Context, work workdata.Work, packet proactivitydata.Packet, query proactivitydata.LocalQuery) (proactivitydata.LocalSearch, error) {
	result := proactivitydata.LocalSearch{Query: query, ReadAt: time.Now().UTC(), Sources: []proactivitydata.LocalSource{}}
	if !query.Valid() || !packet.LocalResearch.Valid(packet.SessionID) || packet.SessionID != work.SessionID || !work.KindPolicy().Observation {
		return result, recorderr.ErrInvalid
	}
	if packet.LocalResearch != nil {
		for _, prior := range packet.LocalResearch.Searches {
			if prior.Query.Key() == query.Key() {
				return result, recorderr.ErrConflict
			}
		}
		if len(packet.LocalResearch.Searches) >= proactivitydata.LocalQueryLimit {
			return result, recorderr.ErrInvalid
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	err := s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		if err := localPacketCurrent(ctx, tx, work, packet); err != nil {
			return err
		}
		var rows *sql.Rows
		var err error
		text := strings.TrimSpace(query.Text)
		switch query.Kind {
		case "messages":
			rows, err = tx.QueryContext(ctx, `SELECT m.message_id,m.role,COALESCE(m.body,''),m.created_at
 FROM active_session_events se JOIN active_messages m USING(event_seq) JOIN chat_events e USING(event_seq)
 WHERE se.session_id=?1 AND e.visibility='visible' AND m.role IN ('user','assistant')
 AND `+common.MessageNotForgotten+` AND m.event_seq<=?3
 AND instr(lower(COALESCE(m.body,'')),lower(?2))>0 ORDER BY m.event_seq DESC LIMIT 8`, work.SessionID, text, packet.MessageThrough)
			if err != nil {
				return err
			}
			values, err := common.CollectRows(rows, func(row common.Scanner) (proactivitydata.Message, error) {
				var v proactivitydata.Message
				err := row.Scan(&v.ID, &v.Role, &v.Text, common.TimeInto(&v.At))
				return v, err
			})
			if err != nil {
				return err
			}
			for _, v := range values {
				result.Sources = append(result.Sources, proactivitydata.LocalMessageSource(work.SessionID, v))
			}
		case "goals":
			rows, err = tx.QueryContext(ctx, `SELECT `+transaction.GoalColumns+` FROM active_goals WHERE session_id=?1 AND coalesce(updated_at,created_at)<=?4 AND (?3='' OR goal_id=?3)
 AND (?2='' OR instr(lower(body || ' ' || COALESCE(title,'') || ' ' || COALESCE(summary,'')),lower(?2))>0)
 ORDER BY updated_at DESC NULLS LAST,goal_id LIMIT 8`, work.SessionID, text, query.GoalID, common.TimeBind(packet.ObservedAt))
			if err != nil {
				return err
			}
			values, err := common.CollectRows(rows, func(row common.Scanner) (goalsdata.Goal, error) { return transaction.ScanGoal(row) })
			if err != nil {
				return err
			}
			for _, v := range values {
				result.Sources = append(result.Sources, proactivitydata.LocalGoalSource(work.SessionID, v))
			}
		case "progress":
			rows, err = tx.QueryContext(ctx, `SELECT ge.goal_id,ge.entry_id,ge.body,ge.created_at FROM active_goal_entries ge
 JOIN active_goals g ON g.session_id=ge.session_id AND g.goal_id=ge.goal_id
 WHERE ge.session_id=?1 AND ge.created_at<=?4 AND (?3='' OR ge.goal_id=?3) AND (?2='' OR instr(lower(ge.body),lower(?2))>0)
 ORDER BY ge.created_at DESC,ge.goal_id,ge.entry_id LIMIT 8`, work.SessionID, text, query.GoalID, common.TimeBind(packet.ObservedAt))
			if err != nil {
				return err
			}
			values, err := common.CollectRows(rows, func(row common.Scanner) (proactivitydata.GoalProgress, error) {
				var v proactivitydata.GoalProgress
				err := row.Scan(&v.GoalID, &v.ID, &v.Body, common.TimeInto(&v.At))
				return v, err
			})
			if err != nil {
				return err
			}
			for _, v := range values {
				result.Sources = append(result.Sources, proactivitydata.LocalProgressSource(work.SessionID, v))
			}
		}
		// Verify the full observations and the owning lease after reading as well.
		if err := localPacketCurrent(ctx, tx, work, packet); err != nil {
			return err
		}
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		return transaction.LocalResearchCurrent(ctx, tx, work.SessionID, &proactivitydata.LocalResearch{Version: 1, Searches: []proactivitydata.LocalSearch{result}})
	})
	return result, err
}

func LocalSnapshotTransaction(tx *common.Tx) *common.Tx {
	wrapped := common.TransactionMetadata(tx)
	wrapped.LocalReadSnapshot = true
	return tx
}

func (s *IdeasStore) LocalResearchCurrent(ctx context.Context, sid string, r *proactivitydata.LocalResearch) error {
	if r == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Display readers get a stable snapshot without locks; activation separately
	// rechecks all dependencies in its publishing transaction.
	return s.Transaction(ctx, &sql.TxOptions{ReadOnly: true}, func(tx *common.Tx) error {
		return transaction.LocalResearchCurrent(ctx, LocalSnapshotTransaction(tx), sid, r)
	})
}

func localPacketCurrent(ctx context.Context, tx *common.Tx, work workdata.Work, p proactivitydata.Packet) error {
	if p.LocalResearch == nil || p.LocalResearch.Maintenance || !p.LocalResearch.Valid(work.SessionID) || work.SessionID != p.SessionID {
		return recorderr.ErrInvalid
	}
	// The checkpoint may extend research, but cannot replace the admitted
	// facts, advance the search boundary or revise the admission.
	var admitted proactivitydata.Packet
	var enabled bool
	err := tx.QueryRowContext(ctx, `SELECT p.is_primary AND a.archived_at IS NULL AND p.settings_json->'followups'='true' AND p.research_generation=?2,c.packet_json
 FROM active_session_settings p JOIN active_sessions a USING(session_id)
 JOIN proactivity_checks c USING(session_id) WHERE session_id=?1 AND c.work_id=?3`, p.SessionID, p.ResearchEpoch, work.ID).Scan(&enabled, common.JsonInto(&admitted))
	if errors.Is(err, sql.ErrNoRows) {
		return recorderr.ErrConflict
	}
	if err != nil {
		return err
	}
	if !enabled || p.ResearchEpoch <= 0 {
		telemetry.Logger(ctx).InfoContext(ctx, proactivitydata.EvidenceChangeEvent, "reason", "session_or_permission_changed")
		return recorderr.ErrConflict
	}
	if admitted.LocalResearch == nil || admitted.Signature != p.Signature ||
		admitted.CheckDue != p.CheckDue || admitted.NewFacts != p.NewFacts ||
		admitted.QuietFrom != p.QuietFrom || admitted.QuietTo != p.QuietTo || admitted.QuietTimeZone != p.QuietTimeZone ||
		admitted.LocalTime != p.LocalTime || admitted.TimeZone != p.TimeZone || proactivitydata.Digest(admitted.LastDeliveredAt) != proactivitydata.Digest(p.LastDeliveredAt) ||
		admitted.MessageThrough != p.MessageThrough || !admitted.ObservedAt.Equal(p.ObservedAt) || proactivitydata.Digest(admitted.Trigger) != proactivitydata.Digest(p.Trigger) ||
		proactivitydata.Digest(admitted.Evaluation) != proactivitydata.Digest(p.Evaluation) || proactivitydata.Digest(admitted.LocalResearch.Baseline) != proactivitydata.Digest(p.LocalResearch.Baseline) {
		return recorderr.ErrConflict
	}
	if current := common.TransactionContext(tx); current != nil && current.Unavailable {
		return recorderr.ErrConflict
	}
	p.ConnectorDefinitions, err = common.TransactionDefinitions(ctx, tx)
	if err != nil {
		return err
	}
	p.Capabilities = tx.Rules.Ideas.Capabilities()
	if p.Signature != proactivitydata.ProactiveFactSignature(p, proactivitydata.ProactiveSourceIDs(p)) {
		return recorderr.ErrConflict
	}
	// New activity belongs to the next observation. A deleted app must
	// disappear before a resumed observation can reuse the frozen excerpt.
	if len(p.Apps) > 0 {
		var live int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM active_session_settings p JOIN active_sessions a USING(session_id)
 WHERE p.kind='app' AND a.archived_at IS NULL AND p.session_id IN (SELECT value->>'id' FROM json_each(?1))`, common.JsonBind(p.Apps)).Scan(&live); err != nil {
			return err
		}
		if live != len(p.Apps) {
			return recorderr.ErrConflict
		}
	}
	return transaction.ObservationSourcesCurrent(ctx, tx, work.SessionID, p.LocalResearch)
}
