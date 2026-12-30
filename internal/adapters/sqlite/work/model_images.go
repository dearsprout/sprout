package work

import (
	"context"
	"regexp"
)

// InheritedContext contains a JSON-encoded list of items inside the work and
// mailbox JSON. Match the same field in both plain and escaped records.
var snapshotDigest = regexp.MustCompile(`sha256\\*"\s*:\s*\\*"([a-f0-9]{64})\\*"`)

// VisitModelImages reads one WAL snapshot. Filter records by a cheap literal
// before joining owners, without parsing the full journal as JSON. Child runs
// inherit the owning work's session, regardless of their run ID.
func (s *WorkStore) VisitModelImages(ctx context.Context, visit func(session, digest string)) error {
	rows, err := s.Pool.QueryContext(ctx, `WITH refs(work_id,body) AS (
 SELECT c.work_id,i.item_json FROM run_items i CROSS JOIN run_cursors c USING(run_id) WHERE instr(CAST(i.item_json AS BLOB),CAST('sha256' AS BLOB))
 UNION ALL SELECT c.work_id,a.result_json FROM run_call_receipts a CROSS JOIN run_cursors c USING(run_id) WHERE instr(a.result_json,'sha256')
 UNION ALL SELECT work_id,cursor_json FROM run_cursors WHERE instr(cursor_json,'sha256')
 UNION ALL SELECT work_id,item_json FROM run_inputs WHERE instr(item_json,'sha256')
 UNION ALL SELECT work_id,payload_json FROM run_events WHERE instr(payload_json,'sha256')
 UNION ALL SELECT work_id,payload_json FROM work_records WHERE instr(payload_json,'sha256')
 UNION ALL SELECT work_id,payload_json FROM feed_records WHERE instr(payload_json,'sha256')
 UNION ALL SELECT work_id,checkpoint_json FROM work_executions WHERE instr(checkpoint_json,'sha256')
 UNION ALL SELECT work_id,payload_json FROM restart_checkpoints WHERE instr(payload_json,'sha256')
 UNION ALL SELECT work_id,metadata_json FROM active_work_items WHERE instr(metadata_json,'sha256')
 UNION ALL SELECT work_id,text FROM work_inputs WHERE instr(text,'sha256')
 ) SELECT w.session_id,r.body FROM refs r CROSS JOIN active_work_items w USING(work_id)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var session, body string
		if err := rows.Scan(&session, &body); err != nil {
			return err
		}
		for _, match := range snapshotDigest.FindAllStringSubmatch(body, -1) {
			visit(session, match[1])
		}
	}
	return rows.Err()
}
