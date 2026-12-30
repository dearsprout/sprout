package work

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
)

// Only the original tool result can back a receipt. A revision, a quoted
// digest used for delivery authorization, or a divergent body stays intact.
const duplicateReceipts = `SELECT i.item_seq,a.rowid,a.result_json,json_set(json_remove(a.result_json,'$.Text'),'$.TextSeq',i.item_seq)
 FROM run_items i CROSS JOIN run_call_receipts a
 ON a.run_id=i.run_id AND a.step_seq=i.item_json->>'ToolRound' AND a.call_id=i.item_json->>'$.Message.Parts[0].ToolResult.CallID'
 WHERE i.run_id=? AND i.item_seq>? AND instr(CAST(i.item_json AS BLOB),CAST('"ToolRound"' AS BLOB))
 AND i.item_json->>'Source'='tool' AND coalesce(json_array_length(i.item_json,'$.Replaces'),0)=0
 AND a.result_json->>'EvidenceDigest' IS NULL AND a.result_json->>'Text'<>''
 AND a.result_json->>'Text'=i.item_json->>'$.Message.Parts[0].ToolResult.Content[0].Text'
 ORDER BY i.item_seq LIMIT 64`

type duplicateReceipt struct {
	seq, rowID        int64
	original, compact string
}

// CompactCallReceipts examines only runs that still have receipt bodies.
// Journal matching runs outside the writer. Recent actions and resumable
// tasks retain the journal itself under the stricter prunableRun checks.
func (s *WorkStore) CompactCallReceipts(ctx context.Context, now time.Time) (int64, error) {
	var total int64
	var after string
	for {
		rows, err := s.Pool.QueryContext(ctx, `SELECT DISTINCT run_id FROM run_call_receipts
 WHERE run_id>? AND instr(result_json,'"Text"') AND result_json->>'Text'<>'' AND result_json->>'EvidenceDigest' IS NULL
 ORDER BY run_id LIMIT 128`, after)
		if err != nil {
			return total, err
		}
		ids, err := common.CollectRows(rows, common.ScanScalar[string])
		if err != nil || len(ids) == 0 {
			return total, err
		}
		for _, id := range ids {
			var seq int64
			for {
				rows, err := s.Pool.QueryContext(ctx, duplicateReceipts, id, seq)
				if err != nil {
					return total, err
				}
				batch, err := common.CollectRows(rows, func(row common.Scanner) (duplicateReceipt, error) {
					var v duplicateReceipt
					err := row.Scan(&v.seq, &v.rowID, &v.original, &v.compact)
					return v, err
				})
				if err != nil {
					return total, err
				}
				if len(batch) == 0 {
					break
				}
				n, err := s.compactReceiptBatch(ctx, id, now, batch)
				if err != nil {
					return total, err
				}
				total += n
				if n == 0 || len(batch) < 64 {
					break
				}
				seq = batch[len(batch)-1].seq
			}
			after = id
		}
	}
}

func (s *WorkStore) compactReceiptBatch(ctx context.Context, id string, now time.Time, batch []duplicateReceipt) (int64, error) {
	var changed int64
	err := s.Write(ctx, func(tx *common.Tx) error {
		var seq, final, pruned int64
		err := tx.QueryRowContext(ctx, settledRun, id, common.TimeBind(now), common.TimeBind(now)).Scan(&seq, &final, &pruned)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, r := range batch {
			// The log is append-only except for retention. Recheck that the
			// entry still exists and the receipt has not changed since selection.
			res, err := tx.ExecContext(ctx, `UPDATE run_call_receipts SET result_json=?
 WHERE rowid=? AND run_id=? AND result_json=? AND EXISTS(
 SELECT 1 FROM run_items WHERE run_id=run_call_receipts.run_id AND item_seq=?)`, r.compact, r.rowID, id, r.original, r.seq)
			if err != nil {
				return err
			}
			changed += common.Affected(res)
		}
		return nil
	})
	return changed, err
}
