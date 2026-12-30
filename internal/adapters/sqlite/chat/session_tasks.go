package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
)

// moveSessionTasks runs under the same writer lock as claims, scheduler
// ticks, and session lifecycle changes. Only archiving transfers delivery.
func moveSessionTasks(ctx context.Context, tx *common.Tx, source string) error {
	rows, err := tx.QueryContext(ctx, `SELECT i.job_id FROM active_job_inputs i
		WHERE i.session_id=?1 AND (i.status IN ('scheduled','paused') OR
			(i.status='done' AND EXISTS (SELECT 1 FROM deliveries o
				WHERE o.job_id=i.job_id AND o.status='pending')))
		ORDER BY i.job_id`, source)
	if err != nil {
		return err
	}
	ids, err := common.CollectRows(rows, common.ScanScalar[string])
	if err != nil || len(ids) == 0 {
		return err
	}

	var primary string
	err = tx.QueryRowContext(ctx, `SELECT s.session_id FROM active_sessions s JOIN active_session_settings p USING(session_id)
		WHERE p.is_primary AND s.archived_at IS NULL`).Scan(&primary)
	if errors.Is(err, sql.ErrNoRows) {
		return chatdata.ErrPrimaryRequiredForTasks
	}
	if err != nil {
		return err
	}
	if err := movePendingTaskDeliveries(ctx, tx, ids, source, primary); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE job_inputs SET session_id=?2 WHERE job_id IN (SELECT value FROM json_each(?1))`, common.JsonArray(ids), primary); err != nil {
		return err
	}
	for _, id := range ids {
		task, err := transaction.ScanTask(tx.QueryRowContext(ctx, transaction.TaskSelect+" WHERE j.job_id=?1", id))
		if err != nil {
			return err
		}
		if err := transaction.AppendTaskUpdate(ctx, tx, task); err != nil {
			return err
		}
		task.SessionID = source
		if err := transaction.AppendTaskEvent(ctx, tx, task, primary); err != nil {
			return err
		}
	}
	return nil
}

func movePendingTaskDeliveries(ctx context.Context, tx *common.Tx, ids []string, source, primary string) error {
	rows, err := tx.QueryContext(ctx, `SELECT delivery_id,payload_json FROM deliveries
		WHERE job_id IN (SELECT value FROM json_each(?1)) AND status='pending'`, common.JsonArray(ids))
	if err != nil {
		return err
	}
	type pending struct {
		Key     string
		Payload []byte
	}
	items, err := common.CollectRows(rows, func(row common.Scanner) (pending, error) {
		var v pending
		err := row.Scan(&v.Key, &v.Payload)
		return v, err
	})
	if err != nil {
		return err
	}
	destination, err := json.Marshal(primary)
	if err != nil {
		return err
	}
	for _, item := range items {
		var fields map[string]json.RawMessage
		var owner string
		if json.Unmarshal(item.Payload, &fields) != nil || json.Unmarshal(fields["sessionId"], &owner) != nil || owner != source {
			continue
		}
		fields["sessionId"] = destination
		raw, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE deliveries SET payload_json=?2 WHERE delivery_id=?1`,
			item.Key, string(raw)); err != nil {
			return err
		}
	}
	return nil
}
