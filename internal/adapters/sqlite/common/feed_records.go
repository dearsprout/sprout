package common

import (
	"context"
	"encoding/json"
)

func SaveFeedRecord(ctx context.Context, tx *Tx, owner, key string, raw json.RawMessage) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO feed_records VALUES(?,?,?) ON CONFLICT(work_id,record_id) DO UPDATE SET payload_json=excluded.payload_json`, owner, key, string(raw))
	return err
}
