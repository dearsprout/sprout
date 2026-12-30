package transaction

import (
	"context"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	setup "github.com/dearsprout/sprout/internal/features/setup/contract"
)

// The wait can already have been consumed and the worker may even be
// thinking. Revoke its lease in the same transaction as the new message.
// Input explicitly appended to the same work still belongs to that work.
func supersedeConnectorContinuations(ctx context.Context, tx *common.Tx, session, work string, seq int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT w.work_id FROM active_work_items w
		JOIN work_executions x USING(work_id)
		JOIN active_messages source ON source.message_id=x.input_message_id
		WHERE w.session_id=?1 AND w.status IN ('queued','running') AND w.kind='chat'
		AND w.work_id<>?2 AND source.event_seq<?3 AND w.metadata_json->>'connectorContinuation'<>''
		AND NOT EXISTS (SELECT 1 FROM work_inputs i WHERE i.work_id=w.work_id)`, session, work, seq)
	if err != nil {
		return err
	}
	ids, err := common.CollectRows(rows, common.ScanScalar[string])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := cancelWork(ctx, tx, id, true, false); err != nil {
			return err
		}
		// Cancellation can be refused after an effect. Only a revoked, still
		// silent installation may lend its fact to a later user turn.
		if _, err := tx.ExecContext(ctx, `UPDATE work_items
			SET metadata_json=json_set(metadata_json,'$.pendingInstallFrom',?2)
			WHERE work_id=?1 AND status='cancelled' AND metadata_json->>'connectorContinuation' GLOB ?3
			AND NOT EXISTS (SELECT 1 FROM run_events r JOIN chat_events e USING(event_seq)
				WHERE r.work_id=?1 AND e.visibility='visible' AND e.role='assistant')`, id, seq, setup.InstallWaitPrefix+"*"); err != nil {
			return err
		}
	}
	return nil
}

func connectorConnectReferences(ctx context.Context, tx *common.Tx, work string) ([]chatdata.Card, error) {
	rows, err := tx.QueryContext(ctx, "SELECT connector_id,name FROM connector_waits WHERE work_id=? AND expires_at>utc_now() AND connector_id NOT GLOB ? ORDER BY rowid", work, setup.InstallWaitPrefix+"*")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []chatdata.Card
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		result = append(result, chatdata.WaitCard(id, name))
	}
	return result, rows.Err()
}
