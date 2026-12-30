package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	delivery "github.com/dearsprout/sprout/internal/features/delivery/contract"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func (s *ChatStore) ConsumeWatcherReview(ctx context.Context, workID, key string, digest [32]byte) (int64, error) {
	// Consumption is single-use, including after a deny/ask cycle and a restart.
	var revision int64
	err := s.Write(ctx, func(tx *common.Tx) error {
		return transaction.Missing(tx.QueryRowContext(ctx, `UPDATE work_records SET payload_json=json_set(payload_json,'$.used',1)
 WHERE work_id=?1 AND domain='exec_review:'||?2 AND payload_json->>'callSha256'=hex(?3)
 AND payload_json->>'watcher'=1 AND payload_json->>'used' IS NULL
 AND payload_json->>'policyRevision'=(SELECT revision FROM permission_policy WHERE singleton AND exec_mode='ask')
 AND EXISTS(SELECT 1 FROM active_work_items WHERE work_id=?1 AND status='running')
 RETURNING payload_json->>'policyRevision'`, workID, key, digest[:]).Scan(&revision))
	})
	return revision, err
}

const wakePending = `EXISTS(SELECT 1 FROM active_work_items a WHERE a.work_id=w.wake_work_id AND a.terminalized_at IS NULL)`

func (s *ChatStore) DueWatchers(ctx context.Context, now time.Time) ([]data.Watcher, error) {
	if s.Restarting.Load() {
		return nil, nil
	}
	rows, err := s.Pool.QueryContext(ctx, watcherDetail+`JOIN active_sessions z USING(session_id)
 WHERE w.trigger_kind='script' AND w.is_enabled=1 AND w.next_run_at<=? AND z.archived_at IS NULL
 AND EXISTS(SELECT 1 FROM permission_policy WHERE exec_mode='ask')
 AND NOT EXISTS(SELECT 1 FROM active_session_settings WHERE is_primary AND json_extract(settings_json,'$.followups')=0)
 ORDER BY w.next_run_at,w.watcher_id LIMIT 2`, common.TimeBind(now))
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (data.Watcher, error) { return scanWatcher(row, true) })
}

func (s *ChatStore) WatcherInput(ctx context.Context, w data.Watcher, policy int64, dry bool) ([]byte, error) {
	var state []byte
	var skip bool
	err := s.Write(ctx, func(tx *common.Tx) error {
		if err := checkWatcherPolicy(ctx, tx, w.SessionID, policy); err != nil {
			return err
		}
		if w.Revision == 0 {
			if !dry {
				return watcherLimit(ctx, tx, w.SessionID, w.ID)
			}
			return nil
		}
		var busy bool
		err := tx.QueryRowContext(ctx, `SELECT content,`+wakePending+` FROM active_watchers w WHERE watcher_id=? AND session_id=? AND revision=? AND (is_enabled OR ?)
 AND (? OR (authorization_sha256=? AND body=?))`, w.ID, w.SessionID, w.Revision, dry, dry, w.Authorization, w.Script).Scan(&state, &busy)
		if err != nil {
			return transaction.Missing(err)
		}
		if busy {
			skip = true
			if dry || w.NextRunAt == nil || w.NextRunAt.After(time.Now()) {
				return nil
			}
			if _, err := tx.ExecContext(ctx, `UPDATE watchers SET next_run_at=?,revision=revision+1 WHERE watcher_id=?`, common.TimeBind(time.Now().Add(time.Duration(w.Interval)*time.Second)), w.ID); err != nil {
				return err
			}
			return transaction.WatcherChanged(ctx, tx, w.SessionID, w.ID)
		}
		return nil
	})
	if err == nil && skip {
		return nil, record.ErrConflict
	}
	return state, err
}

func (s *ChatStore) FinishWatcher(ctx context.Context, w data.Watcher, r data.WatcherResult) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if err := checkWatcherPolicy(ctx, tx, w.SessionID, 0); err != nil {
			return err
		}
		dry := r.Trigger == "dry_run"
		current, err := common.ScanScalar[bool](tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_watchers w WHERE watcher_id=? AND session_id=? AND revision=?
 AND (? OR (is_enabled AND authorization_sha256=? AND NOT `+wakePending+`)))`, w.ID, w.SessionID, w.Revision, dry, w.Authorization))
		if err != nil {
			return err
		}
		if !current {
			return record.ErrConflict
		}
		if !dry {
			// Revision is advanced only by the transaction committing the new state.
			// A retry sees either the old revision and no work, or the new revision.
			key := common.SHA256Hex([]byte(fmt.Sprintf("watcher:%s:%s:%d", w.SessionID, w.ID, w.Revision)))
			var wake string
			if r.WatcherRun.Status == "wake" {
				wake = key
				var item work.Work
				if err := transaction.Submit(ctx, tx, work.Submission{ID: key, SessionID: w.SessionID, Kind: work.KindResearch, Text: w.Prompt, Scheduled: true}, &item); err != nil {
					return err
				}
				evidence, err := json.Marshal(r.Observation)
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO work_records(work_id,domain,payload_json)
 SELECT ?,'watcher_origin',json_object('creator',created_by_work_id) FROM active_watchers WHERE watcher_id=? AND session_id=? AND revision=?`, key, w.ID, w.SessionID, w.Revision); err != nil {
					return err
				}
				if err := transaction.StoreDomain(ctx, tx, key, "watcher_evidence", json.RawMessage(evidence)); err != nil {
					return err
				}
			}
			if r.StopReason != "" {
				msg := delivery.Delivery{SessionID: w.SessionID, Text: fmt.Sprintf("监听器「%s」已停用。%s。", w.Name, r.StopReason)}
				if err := transaction.Enqueue(ctx, tx, "watcher-failed:"+key, "", key, msg, "pending", time.Now()); err != nil {
					return err
				}
			}
			_, err = tx.ExecContext(ctx, `UPDATE watchers SET revision=revision+1,last_run_at=?2,last_status=?3,
 failure_count=CASE WHEN ?3='failed' THEN failure_count+1 ELSE 0 END,content=CASE WHEN ?3='failed' THEN content ELSE ?4 END,
 wake_work_id=nullif(?5,''),disabled_reason=?6,is_enabled=(?6=''),next_run_at=CASE WHEN ?6='' THEN ?7 END
 WHERE watcher_id=?1`, w.ID, common.TimeBind(r.StartedAt), r.WatcherRun.Status, r.State, wake, r.StopReason, common.TimeBind(r.Next))
			if err != nil {
				return err
			}
		}
		if err := transaction.RecordWatcherRun(ctx, tx, w.ID, r.WatcherRun); err != nil {
			return err
		}
		return transaction.WatcherChanged(ctx, tx, w.SessionID, w.ID)
	})
}
