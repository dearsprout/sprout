package common

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func CommitRun(ctx context.Context, tx *Tx, owner, id string, items []agent.Item, cp agent.Checkpoint) error {
	raw, err := json.Marshal(cp)
	if err != nil {
		return err
	}
	seq := cp.ItemSeq - int64(len(items))
	if seq == 0 {
		if _, err := tx.ExecContext(ctx, "INSERT INTO run_cursors VALUES(?,?,0,'{}') ON CONFLICT DO NOTHING", id, owner); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, "UPDATE run_cursors SET item_seq=?,cursor_json=? WHERE run_id=? AND item_seq=? AND work_id=? AND json_type(cursor_json,'$.PrunedCount') IS NULL", cp.ItemSeq, string(raw), id, seq, owner)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return job.ErrLease
	}
	for _, v := range items {
		seq++
		if v.Seq != seq {
			return recorderr.ErrInvalid
		}
		for _, p := range v.Message.Parts {
			if p.Image != nil && len(p.Image.Data) != 0 {
				return recorderr.ErrInvalid
			}
			if p.ToolResult != nil {
				for _, c := range p.ToolResult.Content {
					if c.Image != nil && len(c.Image.Data) != 0 {
						return recorderr.ErrInvalid
					}
				}
			}
		}
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO run_items VALUES(?,?,?)", id, seq, string(b)); err != nil {
			return err
		}
	}
	if cp.Thread != nil {
		return commitThread(ctx, tx, owner, id, cp, *cp.Thread)
	}
	return nil
}

type RunReader interface {
	Queryer
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// The cursor counts the retained journal and any retired prefix. A final
// item may be retained even when it falls inside the retired prefix.
func verifyRunCounts(ctx context.Context, tx *Tx) error {
	var broken bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM run_cursors c JOIN active_work_items w USING(work_id)
 WHERE c.item_seq<>coalesce(c.cursor_json->>'ItemSeq',0)
 OR EXISTS(SELECT 1 FROM run_items i WHERE i.run_id=c.run_id AND
     (i.item_seq>c.item_seq OR i.item_seq IS NOT i.item_json->>'Seq' OR
      (i.item_seq<=c.cursor_json->>'PrunedCount' AND i.item_seq IS NOT c.cursor_json->>'FinalSeq')))
 OR c.item_seq<>coalesce(c.cursor_json->>'PrunedCount',0)+(SELECT count(*) FROM run_items i WHERE i.run_id=c.run_id)
 OR (c.cursor_json->>'PrunedCount' IS NOT NULL AND
     (w.status NOT IN ('completed','failed','cancelled') OR c.cursor_json->>'PrunedCount'<=0 OR
      (c.cursor_json->>'FinalSeq'>0 AND NOT EXISTS(SELECT 1 FROM run_items i WHERE i.run_id=c.run_id AND i.item_seq=c.cursor_json->>'FinalSeq')))))`).Scan(&broken)
	if err != nil {
		return err
	}
	if broken {
		return errors.New("incomplete run log")
	}
	return nil
}

func LoadRun(ctx context.Context, db RunReader, id string) (agent.Checkpoint, []agent.Item, bool, error) {
	// Read cursor and items in a single SQLite snapshot, including when a
	// retention batch commits concurrently. Sequence zero is reserved for the
	// cursor. An active run always requires the complete journal.
	var saved struct {
		agent.Checkpoint
		PrunedCount int64
	}
	rows, err := db.QueryContext(ctx, `SELECT 0 AS n,c.cursor_json,c.item_seq,w.status IN ('completed','failed','cancelled')
 FROM run_cursors c JOIN active_work_items w USING(work_id) WHERE c.run_id=?1
 UNION ALL SELECT item_seq,item_json,NULL,NULL FROM run_items WHERE run_id=?1 ORDER BY n`, id)
	if err != nil {
		return saved.Checkpoint, nil, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return saved.Checkpoint, nil, false, rows.Err()
	}
	var n, seq int64
	var terminal bool
	if err := rows.Scan(&n, JsonInto(&saved), &seq, &terminal); err != nil {
		return saved.Checkpoint, nil, false, err
	}
	incomplete := errors.New("incomplete run log")
	if n != 0 || seq != saved.ItemSeq || saved.PrunedCount < 0 || saved.PrunedCount > seq || (saved.PrunedCount > 0 && !terminal) {
		return saved.Checkpoint, nil, true, incomplete
	}
	var items []agent.Item
	for rows.Next() {
		var it agent.Item
		var unused any
		if err := rows.Scan(&n, JsonInto(&it), &unused, &unused); err != nil {
			return saved.Checkpoint, nil, true, err
		}
		if it.Seq != n || n > seq || (n <= saved.PrunedCount && n != saved.FinalSeq) {
			return saved.Checkpoint, nil, true, incomplete
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return saved.Checkpoint, nil, true, err
	}
	if int64(len(items))+saved.PrunedCount != seq {
		return saved.Checkpoint, nil, true, incomplete
	}
	return saved.Checkpoint, items, true, nil
}

func ReadItems(ctx context.Context, db Queryer, q, id string, seq int64) ([]agent.Item, error) {
	rows, err := db.QueryContext(ctx, q, id, seq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []agent.Item
	for rows.Next() {
		var raw string
		var v agent.Item
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &v); err != nil {
			return nil, err
		}
		items = append(items, v)
	}
	return items, rows.Err()
}

func CallBinding(c tool.Call) string {
	raw, _ := json.Marshal([]any{c.Name, c.Version, c.Arguments, c.Scope})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}
