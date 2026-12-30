package settings

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func (s *SettingsStore) ModelPauses(ctx context.Context) ([]data.Pause, error) {
	rows, err := s.Pool.QueryContext(ctx, "SELECT account_id,config_modified_at,next_attempt_at,delay_seconds FROM model_pauses")
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (data.Pause, error) {
		var p data.Pause
		var stamp, next time.Time
		err := row.Scan(&p.Account, common.TimeInto(&stamp), common.TimeInto(&next), &p.Delay)
		p.Stamp, p.Next = stamp.UnixNano(), next.Unix()
		return p, err
	})
}

func (s *SettingsStore) SaveModelPause(ctx context.Context, p data.Pause, notice string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if p.Delay == 0 {
			_, err := tx.ExecContext(ctx, "DELETE FROM model_pauses WHERE account_id=?", p.Account)
			return err
		}
		result, err := tx.ExecContext(ctx, "INSERT INTO model_pauses(account_id,config_modified_at,next_attempt_at,delay_seconds) VALUES(?,?,?,?) ON CONFLICT DO NOTHING", p.Account, common.TimeBind(time.Unix(0, p.Stamp)), common.TimeBind(time.Unix(p.Next, 0)), p.Delay)
		if err != nil {
			return err
		}
		if common.Affected(result) == 0 {
			_, err = tx.ExecContext(ctx, "UPDATE model_pauses SET config_modified_at=?,next_attempt_at=?,delay_seconds=? WHERE account_id=?", common.TimeBind(time.Unix(0, p.Stamp)), common.TimeBind(time.Unix(p.Next, 0)), p.Delay, p.Account)
			return err
		}
		session, err := transaction.ScanSession(tx.QueryRowContext(ctx, transaction.PrimarySessionQuery))
		if errors.Is(err, sql.ErrNoRows) {
			session, _, err = transaction.CreateSession(ctx, tx, chat.SessionInput{ID: record.NewID(), Title: "主聊天", Kind: chat.SessionChat})
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "UPDATE session_settings SET is_primary=true WHERE session_id=?", session.ID); err != nil {
				return err
			}
			session.IsPrimary = true
			err = transaction.AppendSessionEvent(ctx, tx, session, "created")
		}
		if err != nil {
			return err
		}
		return transaction.AppendEvent(ctx, tx, session.ID, "", "message.created", notice, "assistant", nil)
	})
}
