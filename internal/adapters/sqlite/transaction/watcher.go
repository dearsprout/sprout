package transaction

import (
	"context"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

func WatcherChanged(ctx context.Context, tx *common.Tx, session, id string) error {
	payload, _ := json.Marshal(map[string]string{"id": id})
	return AppendEvent(ctx, tx, session, "", "watcher.updated", "", "", payload)
}

func RecordWatcherRun(ctx context.Context, tx *common.Tx, id string, r data.WatcherRun) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO watcher_runs(watcher_id,started_at,trigger_kind,status,exit_code,duration_ms,stderr,error_text)
 VALUES(?,?,?,?,?,?,?,?)`, id, common.TimeBind(r.StartedAt), r.Trigger, r.Status, r.ExitCode, r.DurationMS, r.Stderr, r.Error); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM watcher_runs WHERE watcher_id=?1 AND run_seq<=
 (SELECT run_seq FROM watcher_runs WHERE watcher_id=?1 ORDER BY run_seq DESC LIMIT 1 OFFSET 50)`, id)
	return err
}
