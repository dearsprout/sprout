package transaction

import (
	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Each owner encodes only its own state. Unchanged records keep their row.
func StoreDomain(ctx context.Context, tx *common.Tx, id, domain string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if string(raw) == "{}" {
		_, err = tx.ExecContext(ctx, "DELETE FROM work_records WHERE work_id=? AND domain=?", id, domain)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO work_records(work_id,domain,payload_json) VALUES(?,?,?)
ON CONFLICT(work_id,domain) DO UPDATE SET payload_json=excluded.payload_json WHERE payload_json<>excluded.payload_json`, id, domain, string(raw))
	}
	return err
}

func ResumeWork(ctx context.Context, db common.RunReader, row common.Scanner) (workdata.Work, error) {
	var raw json.RawMessage
	w, err := ScanWork(row, &raw)
	if err == nil && len(raw) > 0 && string(raw) != "null" {
		var cursor common.WorkCursor
		if json.Unmarshal(raw, &cursor) != nil || cursor.Version != 11 {
			return workdata.Work{}, recorderr.ErrConflict
		}
		w.Resume, err = common.ReadResume(ctx, db, w.ID)
	}
	return w, err
}

func AdmittedCall(view *workdata.Resume, c tool.Call) (agent.Checkpoint, bool) {
	if view == nil {
		return agent.Checkpoint{}, false
	}
	cp := view.Cursor
	return cp, cp.InFlight != nil && cp.InFlight.ID == c.ID && len(cp.Pending) > 0 && cp.Pending[0] == c.ToolCall && cp.PendingStep == c.Step
}

func CommitIntent(ctx context.Context, tx *common.Tx, w workdata.Work, id string, cp agent.Checkpoint) error {
	if cp.InFlight == nil || len(cp.Pending) == 0 || cp.InFlight.ID != cp.Pending[0].ID {
		return recorderr.ErrInvalid
	}
	if err := common.CommitRun(ctx, tx, w.ID, w.ID, nil, cp); err != nil {
		return err
	}
	return ProjectRun(ctx, tx, w, id, cp, nil)
}
