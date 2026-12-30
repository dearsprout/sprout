package schedules

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
)

const taskDirectoryEventPageSize = 128

const latestRuntimeEvent = `COALESCE((SELECT event_seq FROM chat_events ORDER BY event_seq DESC LIMIT 1),0)`

func (s *SchedulesStore) TaskDirectorySnapshot(ctx context.Context) (schedulesdata.TaskDirectorySnapshot, error) {
	snapshot := schedulesdata.TaskDirectorySnapshot{Tasks: []schedulesdata.Task{}}
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return snapshot, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, transaction.TaskSelect+` WHERE i.archived_at IS NULL AND i.status IN ('scheduled','paused')
		AND EXISTS (SELECT 1 FROM active_sessions s WHERE s.session_id=i.session_id AND s.archived_at IS NULL)
		ORDER BY j.next_run_at,j.job_id`)
	if err != nil {
		return snapshot, err
	}
	for rows.Next() {
		task, err := transaction.ScanTask(rows)
		if err != nil {
			rows.Close()
			return snapshot, err
		}
		snapshot.Tasks = append(snapshot.Tasks, task)
	}
	if err := rows.Err(); err != nil {
		return snapshot, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT `+latestRuntimeEvent).Scan(&snapshot.Revision); err != nil {
		return snapshot, err
	}
	return snapshot, tx.Commit()
}

func (s *SchedulesStore) TaskDirectoryEvents(ctx context.Context, after int64) ([]schedulesdata.TaskDirectoryEvent, int64, error) {
	var raw []byte
	var scannedThrough int64
	// The source session has a mirror event after a task moves. The destination
	// event already describes the instance-level change and its current owner.
	err := s.Pool.QueryRowContext(ctx, `WITH updates AS (
		SELECT e.event_seq,se.session_id,e.payload_json->'data'->>'taskId' AS task_id
		FROM chat_events e JOIN active_session_events se USING(event_seq)
		WHERE e.event_seq>?1 AND e.event_name='task.updated' AND e.visibility='visible'
		  AND e.payload_json->'data'->>'movedToSessionId' IS NULL
		ORDER BY e.event_seq LIMIT ?2
	) SELECT `+latestRuntimeEvent+`, COALESCE((
		SELECT json_group_array(json_object('seq',event_seq,'sessionId',session_id,'taskId',task_id)
			ORDER BY event_seq)
		FROM updates
	),'[]')`, after, taskDirectoryEventPageSize).Scan(&scannedThrough, &raw)
	if err != nil {
		return nil, after, err
	}
	var events []schedulesdata.TaskDirectoryEvent
	if err := json.Unmarshal(raw, &events); err != nil {
		return nil, after, err
	}
	if len(events) == taskDirectoryEventPageSize {
		scannedThrough = events[len(events)-1].Seq
	}
	return events, max(after, scannedThrough), nil
}
