package transaction

import (
	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

const CancellationReport = `{"workReport":"cancellation"}`

func CancelWork(ctx context.Context, tx *common.Tx, id string) error {
	return cancelWork(ctx, tx, id, false, false)
}

// Closing a session cancels every descendant in the same transaction.
// Do not synthesize assistant messages or queue a new parent continuation.
func CancelSessionWork(ctx context.Context, tx *common.Tx, id string) error {
	return cancelWork(ctx, tx, id, false, true)
}

func cancelWork(ctx context.Context, tx *common.Tx, id string, onlyBeforeEffects, closing bool) error {
	var sessionID, agentID, status, kind, delegationRecipient string
	var delegationDepth int
	var scheduled bool
	var started bool
	var view *workdata.Resume
	err := tx.QueryRowContext(ctx, `SELECT w.session_id,w.agent_id,w.status,w.kind,
		COALESCE(w.metadata_json->'scheduled'='true',false),x.checkpoint_json IS NOT NULL,
		COALESCE(w.metadata_json->>'delegationRecipientId',''),
		COALESCE(w.metadata_json->>'delegationDepth',0)
		FROM active_work_items w LEFT JOIN work_executions x USING(work_id) WHERE w.work_id=?1`, id).
		Scan(&sessionID, &agentID, &status, &kind, &scheduled, &started, &delegationRecipient, &delegationDepth)
	if err != nil {
		return Missing(err)
	}
	policy := workdata.MetadataForWork(kind)
	kind = policy.Kind
	if status != "queued" && status != "running" {
		return nil
	}
	var summary string
	if started {
		view, err = common.ReadResume(ctx, tx, id)
		if err != nil {
			return err
		}
	}
	if view != nil {
		effects, uncertain := runagent.Effects(view.Items)
		call, present := view.Cursor.EffectInFlight()
		if onlyBeforeEffects && (present || len(effects) != 0 || len(uncertain) != 0) {
			return nil
		}
		if present {
			const receipt = `{"error":"the turn was cancelled after the tool was admitted; inspect its result before retrying"}`
			if err := insertToolReceipt(ctx, tx, id, agentID, ToolIdentity(id, call.ID, call.Step), receipt, toolresult.ToolUnknown); err != nil {
				return err
			}
			uncertain = append(uncertain, call.Name)
		}
		summary = summarizeCancellation(effects, uncertain)
	}
	if err := Terminalize(ctx, tx, id, agentID, "cancelled", summary, ""); err != nil {
		return err
	}
	if policy.FeedProduction || !closing && kind == workdata.KindSubagent && delegationRecipient != "" && delegationDepth == 1 {
		if err := CancelUnsettledDelegations(ctx, tx, sessionID, id); err != nil {
			return err
		}
	}
	if kind == feeddata.WorkKind {
		if err := FinishFeedRun(ctx, tx, id, "cancelled", ""); err != nil {
			return err
		}
	}
	if !closing && policy.Chat && !scheduled && summary != "" {
		if err := AppendEvent(ctx, tx, sessionID, id, "message.created", summary, "assistant", json.RawMessage(CancellationReport)); err != nil {
			return err
		}
	}
	if kind == feeddata.WireWorkKind {
		return FinishFeedWireJob(ctx, tx, id, "cancelled", "")
	}
	if policy.QuietEvents {
		return nil
	}
	if err := AppendEvent(ctx, tx, sessionID, id, "work.cancelled", "", "", nil); err != nil {
		return err
	}
	if !closing && kind == workdata.KindSubagent && delegationRecipient != "" {
		return NotifyDelegationRecipient(ctx, tx, sessionID, delegationRecipient)
	}
	return nil
}

func summarizeCancellation(effects, unknown []string) string {
	if len(effects)+len(unknown) == 0 {
		return ""
	}
	text := "本轮已停止。"
	if len(effects) > 0 {
		text += "部分操作已经完成。"
	}
	if len(unknown) > 0 {
		text += "有操作的结果尚未确认，请先核对当前状态，再决定是否重试。"
	}
	return text
}
