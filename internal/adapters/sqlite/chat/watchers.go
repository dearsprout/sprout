package chat

import (
	"context"
	"database/sql"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

const watcherColumns = `SELECT w.watcher_id,w.session_id,s.title,w.name,w.prompt,w.trigger_kind,w.interval_seconds,w.timeout_seconds,
 w.is_enabled,w.disabled_reason,w.last_run_at,w.last_status,w.next_run_at,w.created_at,w.revision,w.failure_count`
const watcherFrom = ` FROM active_watchers w JOIN active_session_settings s USING(session_id) `
const watcherDetail = watcherColumns + `,w.match_text,w.notification,w.script_path,w.body,coalesce(w.script_sha256,''),coalesce(w.authorization_sha256,''),w.created_by_work_id` + watcherFrom

func scanWatcher(row common.Scanner, detail bool) (data.Watcher, error) {
	var w data.Watcher
	fields := []any{&w.ID, &w.SessionID, &w.SessionTitle, &w.Name, &w.Prompt, &w.Trigger, &w.Interval, &w.Timeout, &w.Enabled, &w.DisabledReason,
		common.NullableTimeInto(&w.LastRunAt), &w.LastStatus, common.NullableTimeInto(&w.NextRunAt), common.TimeInto(&w.CreatedAt), &w.Revision, &w.Failures}
	if detail {
		fields = append(fields, &w.Match, &w.Notification, &w.ScriptPath, &w.Script, &w.SHA, &w.Authorization, &w.CreatedByWorkID)
	}
	err := row.Scan(fields...)
	return w, transaction.Missing(err)
}

func (s *ChatStore) Watchers(ctx context.Context, session string) ([]data.Watcher, int64, error) {
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, watcherColumns+watcherFrom+`WHERE (?1='' OR w.session_id=?1) ORDER BY w.created_at DESC,w.watcher_id`, session)
	if err != nil {
		return nil, 0, err
	}
	list, err := common.CollectRows(rows, func(row common.Scanner) (data.Watcher, error) { return scanWatcher(row, false) })
	if err != nil {
		return nil, 0, err
	}
	rev, err := common.ScanScalar[int64](tx.QueryRowContext(ctx, "SELECT coalesce(max(event_seq),0) FROM chat_events"))
	if err != nil {
		return nil, 0, err
	}
	return list, rev, tx.Commit()
}

func (s *ChatStore) Watcher(ctx context.Context, session, id string) (data.Watcher, error) {
	return scanWatcher(s.Pool.QueryRowContext(ctx, watcherDetail+`WHERE watcher_id=?1 AND (?2='' OR w.session_id=?2)`, id, session), true)
}
func (s *ChatStore) WatcherRuns(ctx context.Context, session, id string) ([]data.WatcherRun, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT run_seq,started_at,r.trigger_kind,status,exit_code,duration_ms,stderr,error_text
 FROM watcher_runs r JOIN active_watchers w USING(watcher_id) WHERE watcher_id=?1 AND (?2='' OR w.session_id=?2) ORDER BY run_seq DESC LIMIT 50`, id, session)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (data.WatcherRun, error) {
		var r data.WatcherRun
		err := row.Scan(&r.Seq, common.TimeInto(&r.StartedAt), &r.Trigger, &r.Status, &r.ExitCode, &r.DurationMS, &r.Stderr, &r.Error)
		return r, err
	})
}

func (s *ChatStore) WatcherEvents(ctx context.Context, after int64) ([]data.WatcherEvent, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT event_seq,payload_json->'data'->>'id' FROM chat_events
 WHERE event_seq>? AND event_name='watcher.updated' AND visibility='visible' ORDER BY event_seq LIMIT 128`, after)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (data.WatcherEvent, error) {
		var e data.WatcherEvent
		err := row.Scan(&e.Seq, &e.ID)
		return e, err
	})
}

func watcherLimit(ctx context.Context, tx *common.Tx, session, id string) error {
	n, err := common.ScanScalar[int](tx.QueryRowContext(ctx, `SELECT count(*) FROM active_watchers WHERE session_id=? AND trigger_kind='script' AND is_enabled AND watcher_id<>?`, session, id))
	if err == nil && n >= 20 {
		return record.ErrConflict
	}
	return err
}

func (s *ChatStore) SaveWatcher(ctx context.Context, w data.Watcher, run *data.WatcherRun, state []byte, policy int64) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if err := transaction.RequireOpenSession(ctx, tx, w.SessionID); err != nil {
			return err
		}
		if w.Trigger == "script" {
			if policy <= 0 || !w.Authorized() {
				return record.ErrInvalid
			}
			if w.Enabled {
				if err := watcherLimit(ctx, tx, w.SessionID, w.ID); err != nil {
					return err
				}
			}
			if err := checkWatcherPolicy(ctx, tx, w.SessionID, policy); err != nil {
				return err
			}
		} else if w.Trigger != "event" || w.Match == "" || w.Notification == "" {
			return record.ErrInvalid
		}
		if run != nil {
			w.LastRunAt, w.LastStatus = &run.StartedAt, run.Status
		}
		args := []any{w.ID, w.SessionID, w.Name, w.Prompt, w.Trigger, w.Match, w.Notification, w.ScriptPath, w.Script, w.SHA, w.Authorization, w.Interval, w.Timeout, w.Enabled, w.DisabledReason, common.TimeBind(w.NextRunAt), common.TimeBind(w.LastRunAt), w.LastStatus, state, w.CreatedByWorkID}
		query := `INSERT INTO watchers(watcher_id,session_id,name,prompt,trigger_kind,match_text,notification,script_path,body,script_sha256,authorization_sha256,interval_seconds,timeout_seconds,is_enabled,disabled_reason,next_run_at,last_run_at,last_status,content,created_by_work_id)
 VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,nullif(?10,''),nullif(?11,''),?12,?13,?14,?15,?16,?17,?18,?19,?20) ON CONFLICT DO NOTHING`
		if w.Revision != 0 {
			query = `UPDATE watchers SET name=?3,prompt=?4,match_text=?6,notification=?7,script_path=?8,body=?9,script_sha256=nullif(?10,''),authorization_sha256=nullif(?11,''),
 interval_seconds=?12,timeout_seconds=?13,is_enabled=?14,disabled_reason=?15,next_run_at=?16,last_run_at=?17,last_status=?18,content=coalesce(?19,content),created_by_work_id=?20,revision=revision+1
 WHERE watcher_id=?1 AND session_id=?2 AND trigger_kind=?5 AND revision=?21`
			args = append(args, w.Revision)
			tx.StopWatchers(w.SessionID, w.ID)
		}
		tag, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		if common.Affected(tag) == 0 {
			return record.ErrConflict
		}
		if run != nil {
			if err := transaction.RecordWatcherRun(ctx, tx, w.ID, *run); err != nil {
				return err
			}
		}
		return transaction.WatcherChanged(ctx, tx, w.SessionID, w.ID)
	})
}

func checkWatcherPolicy(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, session string, rev int64) error {
	ok, err := common.ScanScalar[bool](db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM permission_policy,active_sessions
 WHERE session_id=?1 AND archived_at IS NULL AND exec_mode='ask' AND (?2=0 OR revision=?2)
 AND NOT EXISTS(SELECT 1 FROM active_session_settings WHERE is_primary AND json_extract(settings_json,'$.followups')=0))`, session, rev))
	if err == nil && !ok {
		return record.ErrConflict
	}
	return err
}

func (s *ChatStore) SetWatcherEnabled(ctx context.Context, session, id string, revision int64, enabled bool) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		w, err := scanWatcher(tx.QueryRowContext(ctx, watcherDetail+`WHERE watcher_id=?1 AND (?2='' OR w.session_id=?2)`, id, session), true)
		if err != nil {
			return err
		}
		if revision != 0 && w.Revision != revision {
			return record.ErrConflict
		}
		if enabled && w.Trigger == "script" {
			if !w.Authorized() {
				return record.ErrInvalid
			}
			if err := checkWatcherPolicy(ctx, tx, w.SessionID, 0); err != nil {
				return err
			}
			if err := watcherLimit(ctx, tx, w.SessionID, id); err != nil {
				return err
			}
		}
		if !enabled {
			tx.StopWatchers(w.SessionID, w.ID)
		}
		if enabled == w.Enabled {
			return nil
		}
		var next *time.Time
		if enabled && w.Trigger == "script" {
			at := time.Now().Add(time.Duration(w.Interval) * time.Second)
			next = &at
		}
		if _, err = tx.ExecContext(ctx, `UPDATE watchers SET is_enabled=?2,next_run_at=?3,disabled_reason=CASE WHEN ?2 THEN '' ELSE '手动停用' END,failure_count=0,revision=revision+1 WHERE watcher_id=?1`, id, enabled, common.TimeBind(next)); err != nil {
			return err
		}
		return transaction.WatcherChanged(ctx, tx, w.SessionID, id)
	})
}

func (s *ChatStore) DeleteWatcher(ctx context.Context, session, id string, revision int64) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		var owner string
		var current int64
		err := tx.QueryRowContext(ctx, `SELECT session_id,revision FROM active_watchers WHERE watcher_id=?1 AND (?2='' OR session_id=?2)`, id, session).Scan(&owner, &current)
		if err != nil {
			return transaction.Missing(err)
		}
		if revision != 0 && revision != current {
			return record.ErrConflict
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM watchers WHERE watcher_id=?", id)
		if err != nil {
			return transaction.Missing(err)
		}
		tx.StopWatchers(owner, id)
		return transaction.WatcherChanged(ctx, tx, owner, id)
	})
}

func (s *ChatStore) PreviewWatchers(ctx context.Context, session, id, body string) ([]data.Watcher, error) {
	rows, err := s.Pool.QueryContext(ctx, watcherDetail+`WHERE w.session_id=?1 AND w.trigger_kind='event' AND
 ((?2='' AND w.is_enabled) OR w.watcher_id=?2) AND w.match_text<>'' AND instr(?3,w.match_text)>0 ORDER BY watcher_id`, session, id, body)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (data.Watcher, error) { return scanWatcher(row, true) })
}
