package transaction

import (
	"context"
	"encoding/hex"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

// projectToolTrace records the observable intent or result in the same
// transaction that appends its model-visible item and advances the cursor.
func projectToolTrace(ctx context.Context, tx *common.Tx, work workdata.Work, agent string, cp runagent.Checkpoint, batch []runagent.Item) error {
	if cp.InFlight != nil && len(cp.Pending) > 0 && cp.Pending[0].ID == cp.InFlight.ID {
		call := cp.Pending[0]
		if err := insertToolIntent(ctx, tx, work, agent, ToolIdentity(work.ID, call.ID, cp.PendingStep), call.Name, call.Arguments); err != nil {
			return err
		}
	}
	for _, last := range batch {
		if last.Role == "tool" && last.CallID() != "" && last.ToolRound > 0 && len(last.Replaces) == 0 {
			id := ToolIdentity(work.ID, last.CallID(), last.ToolRound)
			var admitted bool
			if e := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM tool_calls WHERE tool_execution_id=?)", id).Scan(&admitted); e != nil {
				return e
			}
			if !admitted {
				continue
			}
			if err := insertToolReceipt(ctx, tx, work.ID, agent, id, last.Text(), last.ToolOutcome); err != nil {
				return err
			}
		}
	}
	return nil
}

func ToolIdentity(workID, callID string, round int) string {
	hash := workdata.ToolExecutionDigest(workID, callID, round)
	return hex.EncodeToString(hash[:])
}

func insertToolIntent(ctx context.Context, tx *common.Tx, work workdata.Work, agent, id, name, args string) error {
	var have bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM tool_calls WHERE tool_execution_id=?1)", id).Scan(&have); err != nil || have {
		return err
	}
	seq, err := toolEvent(ctx, tx, work.ID, agent, "tool_call")
	if err != nil {
		return err
	}
	var call int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO tool_calls(event_seq,tool_execution_id,tool_name,status,raw_arguments)
		VALUES(?1,?2,?3,'started',?4) RETURNING tool_call_seq`, seq, id, name, args).Scan(&call); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO context_items(agent_id,event_seq,kind,tool_call_seq,tool_execution_id,tool_name)
		VALUES(?1,?2,'tool_call',?3,?4,?5)`, agent, seq, call, id, name)
	if err != nil {
		return err
	}
	return QueueActivity(ctx, tx, work.ID)
}

func insertToolReceipt(ctx context.Context, tx *common.Tx, workID, agent, id, result string, outcome toolresult.Outcome) error {
	var have bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM tool_outputs WHERE tool_execution_id=?1)", id).Scan(&have); err != nil || have {
		return err
	}
	seq, err := toolEvent(ctx, tx, workID, agent, "tool_output")
	if err != nil {
		return err
	}
	switch outcome {
	case toolresult.ToolCompleted, toolresult.ToolFailed, toolresult.ToolUnknown, toolresult.ToolNotDispatched:
	default:
		return recorderr.ErrInvalid
	}

	var output int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO tool_outputs(event_seq,tool_execution_id,status,output_text)
		VALUES(?1,?2,?3,?4) RETURNING tool_output_seq`, seq, id, outcome, result).Scan(&output); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE tool_calls SET status=?2 WHERE tool_execution_id=?1", id, outcome); err != nil {
		return err
	}
	var success *bool
	if outcome != toolresult.ToolUnknown {
		completed := outcome == toolresult.ToolCompleted
		success = &completed
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO context_items(agent_id,event_seq,kind,tool_output_seq,tool_execution_id,is_successful)
		VALUES(?1,?2,'tool_output',?3,?4,?5)`, agent, seq, output, id, success)
	if err != nil {
		return err
	}
	return QueueActivity(ctx, tx, workID)
}

func toolEvent(ctx context.Context, tx *common.Tx, workID, agent, kind string) (int64, error) {
	var seq int64
	err := tx.QueryRowContext(ctx, `INSERT INTO chat_events(kind,event_name,request_id,transcript_surface,visibility,source,agent_id)
		VALUES (?1,?1,?2,'main_chat','internal','local',?3) RETURNING event_seq`,
		kind, workID, agent).Scan(&seq)
	return seq, err
}
