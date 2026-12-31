package ideas

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *IdeasStore) CheckResolution(ctx context.Context, work workdata.Work, original proactivitydata.Packet) error {
	// Even a previously resolved packet must equal the durable decision. Do
	// not trust a caller-supplied marker as permission to replace its evidence.
	return s.Transaction(ctx, &sql.TxOptions{ReadOnly: true}, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		var stored proactivitydata.Packet
		if err := tx.QueryRowContext(ctx, `SELECT packet_json FROM proactivity_checks WHERE work_id=?1 AND session_id=?2`, work.ID, work.SessionID).Scan(common.JsonInto(&stored)); err != nil {
			return transaction.Missing(err)
		}
		if proactivitydata.Digest(stored) != proactivitydata.Digest(original) {
			return recorderr.ErrConflict
		}
		if original.ConnectorResolution == nil {
			var started bool
			if err := tx.QueryRowContext(ctx, `SELECT checkpoint_json IS NOT NULL AND checkpoint_json<>'null' FROM work_executions WHERE work_id=?1`, work.ID).Scan(&started); err != nil {
				return err
			}
			if started {
				return recorderr.ErrConflict
			}
		}
		var epoch int64
		var eligible bool
		if err := tx.QueryRowContext(ctx, `SELECT research_generation,is_primary AND settings_json->'followups'='true' AND a.archived_at IS NULL
 FROM active_session_settings p JOIN active_sessions a USING(session_id) WHERE session_id=?1`, work.SessionID).Scan(&epoch, &eligible); err != nil {
			return err
		}
		if !eligible || original.ResearchEpoch <= 0 || epoch != original.ResearchEpoch {
			return recorderr.ErrConflict
		}
		return nil
	})
}

func (s *IdeasStore) SaveResolution(ctx context.Context, work workdata.Work, original proactivitydata.Packet, admitted []proactivitydata.ConnectorSource, resolution proactivitydata.ConnectorResolution, unavailableIDs []string) (proactivitydata.Packet, error) {
	var result proactivitydata.Packet
	err := s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		var started bool
		if err := tx.QueryRowContext(ctx, `SELECT checkpoint_json IS NOT NULL AND checkpoint_json<>'null' FROM work_executions WHERE work_id=?1`, work.ID).Scan(&started); err != nil {
			return err
		}
		if started {
			return recorderr.ErrConflict
		}
		var stored proactivitydata.Packet
		if err := tx.QueryRowContext(ctx, `SELECT packet_json FROM proactivity_checks WHERE work_id=?1 AND session_id=?2`, work.ID, work.SessionID).Scan(common.JsonInto(&stored)); err != nil {
			return transaction.Missing(err)
		}
		if proactivitydata.Digest(stored) != proactivitydata.Digest(original) {
			return recorderr.ErrConflict
		}
		current, err := transaction.ConnectorResearchSourcesCurrent(ctx, tx, work.SessionID, common.TransactionResearchPlans(tx), admitted, time.Now())
		if err != nil {
			return err
		}
		if !current || !proactivitydata.ConnectorResearchProven(ctx, admitted) {
			return recorderr.ErrConflict
		}
		// Rebuild history under only the surviving bindings. Source removal
		// alone is insufficient: its derived private drafts must disappear too.
		history, err := transaction.BackgroundPacket(ctx, tx, work.SessionID, original.ObservedAt, true, admitted)
		if err != nil {
			return err
		}
		if err := localPacketCurrent(ctx, tx, work, original); err != nil {
			return err
		}
		result = original
		result.ConnectorSources = admitted
		result.History, result.IdeaHistory, result.Ideas = history.History, history.IdeaHistory, history.Ideas
		result.Signature = proactivitydata.ProactiveFactSignature(result, proactivitydata.ProactiveSourceIDs(result))
		// Record the real sync watermark only after the bounded transient
		// attempts have exhausted. A DB error must not invent recovery state.
		for _, id := range unavailableIDs {
			var verified time.Time
			err := tx.QueryRowContext(ctx, `SELECT verified_at FROM connector_research_sources WHERE source_id=?1 AND session_id=?2 AND research_generation=?3`, id, work.SessionID, original.ResearchEpoch).Scan(common.TimeInto(&verified))
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if resolution.UnavailableVerifiedAt == nil {
				resolution.UnavailableVerifiedAt = map[string]time.Time{}
			}
			resolution.UnavailableVerifiedAt[id] = verified
		}
		result.ConnectorResolution = &resolution
		result.Evaluation = original.Evaluation
		var pendingDaily bool
		if err := tx.QueryRowContext(ctx, "SELECT (is_pending OR mode='ideas') AND admitted_date<>'' FROM idea_schedules WHERE work_id=?1 AND session_id=?2", work.ID, work.SessionID).Scan(&pendingDaily); err != nil {
			return err
		}
		resolution.NoNewFacts = tx.Rules.Proactivity.AlreadyEvaluated(result, pendingDaily)
		raw, err := json.Marshal(result)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE proactivity_checks SET packet_json=?2 WHERE work_id=?1`, work.ID, string(raw))
		return err
	})
	return result, err
}
