package transaction

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"time"
)

func AppendTaskUpdate(ctx context.Context, tx *common.Tx, task schedulesdata.Task) error {
	return AppendTaskEvent(ctx, tx, task, "")
}

func AppendTaskEvent(ctx context.Context, tx *common.Tx, task schedulesdata.Task, movedTo string) error {
	payload, err := json.Marshal(struct {
		TaskID           string     `json:"taskId"`
		State            string     `json:"state"`
		RunState         string     `json:"runState,omitempty"`
		MovedToSessionID string     `json:"movedToSessionId,omitempty"`
		ArchivedAt       *time.Time `json:"archivedAt,omitempty"`
	}{task.ID, task.State, task.RunState, movedTo, task.ArchivedAt})
	if err != nil {
		return err
	}
	return AppendEvent(ctx, tx, task.SessionID, "", "task.updated", "", "", payload)
}

func AppendCurrentTaskUpdate(ctx context.Context, tx *common.Tx, id string) error {
	if id == "" {
		return nil
	}
	task, err := ScanTask(tx.QueryRowContext(ctx, TaskSelect+" WHERE j.job_id=?1 AND i.archived_at IS NULL", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return AppendTaskUpdate(ctx, tx, task)
}

func taskReferencesForWork(ctx context.Context, tx *common.Tx, work workdata.Work) ([]chatdata.Card, error) {
	rows, err := tx.QueryContext(ctx, `SELECT job_id,title FROM active_job_inputs
		WHERE session_id=?1 AND created_by_work_id=?2 AND status<>'cancelled' ORDER BY job_id LIMIT 4`, work.SessionID, work.ID)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (chatdata.Card, error) {
		var ref chatdata.Card
		if err := row.Scan(&ref.ID, &ref.Title); err != nil {
			return ref, err
		}
		ref.Kind = "task"
		return ref, nil
	})
}
