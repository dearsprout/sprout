package schedules

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"time"
)

func (s *SchedulesStore) ArchiveTask(ctx context.Context, sessionID, id string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		var at time.Time
		err := tx.QueryRowContext(ctx, `UPDATE job_inputs SET status='cancelled',archived_at=utc_now()
			WHERE session_id=?1 AND job_id=?2 AND archived_at IS NULL RETURNING archived_at`, sessionID, id).Scan(common.TimeInto(&at))
		if errors.Is(err, sql.ErrNoRows) {
			var archived bool
			err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM active_job_inputs
				WHERE session_id=?1 AND job_id=?2 AND archived_at IS NOT NULL)`, sessionID, id).Scan(&archived)
			if err != nil || archived {
				return err
			}
			return recorderr.ErrNotFound
		}
		if err != nil {
			return err
		}
		// Cancellation can finish several runs. Publish one task event after
		// the archived definition and all cancelled effects have settled.
		if err := stopTaskSchedule(ctx, tx, id); err != nil {
			return err
		}
		return transaction.AppendTaskUpdate(ctx, tx, schedulesdata.Task{ID: id, SessionID: sessionID, State: "cancelled", ArchivedAt: &at})
	})
}
