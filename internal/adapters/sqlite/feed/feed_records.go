package feed

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *FeedStore) LoadFeedRecord(ctx context.Context, w workdata.Work, key string) (json.RawMessage, error) {
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = transaction.AssertLease(ctx, tx, w); err != nil {
		return nil, err
	}
	var raw json.RawMessage
	err = tx.QueryRowContext(ctx, "SELECT payload_json FROM feed_records WHERE work_id=? AND record_id=?", w.ID, key).Scan(common.JsonInto(&raw))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func (s *FeedStore) SaveFeedRecord(ctx context.Context, w workdata.Work, key string, raw json.RawMessage) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, w); err != nil {
			return err
		}
		return common.SaveFeedRecord(ctx, tx, w.ID, key, raw)
	})
}

func (s *FeedStore) SaveDesk(ctx context.Context, w workdata.Work, d feeddata.Desk) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		id, e := transaction.AssertLease(ctx, tx, w)
		if e != nil {
			return e
		}
		return saveDesk(ctx, tx, w, id, d)
	})
}

func saveDesk(ctx context.Context, tx *common.Tx, w workdata.Work, id string, d feeddata.Desk) error {
	if !w.KindPolicy().FeedProduction || !json.Valid(d.Plan) {
		return recorderr.ErrInvalid
	}
	if err := transaction.StoreDomain(ctx, tx, w.ID, "feed", d); err != nil {
		return err
	}
	raw, _ := json.Marshal(common.WorkCursor{Version: 11})
	if _, err := tx.ExecContext(ctx, "UPDATE work_executions SET checkpoint_json=? WHERE work_id=?", string(raw), w.ID); err != nil {
		return err
	}
	return transaction.SaveRestartCursor(ctx, tx, id, w, raw)
}
