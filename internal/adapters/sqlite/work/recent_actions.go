package work

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// The same selection protects the last eligible turn from log retention.
const foregroundTurn = `w.kind='chat'
 AND coalesce(w.metadata_json->>'scheduled',0)=0 AND coalesce(w.metadata_json->>'delegationContinuation',0)=0
 AND coalesce(w.metadata_json->>'backgroundSilent',0)=0 AND w.metadata_json->>'onboardingPhase' IS NULL
 AND w.status IN ('completed','failed','cancelled')`

// Use the preceding foreground mailbox turn even when a background delivery
// intervened. Pair original receipts by round AND call ID. No arguments,
// effect text, raw output or provider metadata leave the query.
func (s *WorkStore) RecentActions(ctx context.Context, w workdata.Work) ([]chatdata.RecentAction, error) {
	rows, err := s.Pool.QueryContext(ctx, `WITH previous AS (
 SELECT w.work_id FROM active_work_items cur JOIN active_work_items w ON w.agent_id=cur.agent_id
 WHERE cur.work_id=?1 AND w.session_id=?2 AND w.acceptance_seq<cur.acceptance_seq AND `+foregroundTurn+`
 ORDER BY w.acceptance_seq DESC LIMIT 1
 ), receipts AS MATERIALIZED (
 SELECT item_seq,run_id,item_json->>'ToolRound' AS step,item_json->>'ToolOutcome' AS outcome,
 coalesce(item_json->>'Effect','')<>'' AS effect,item_json->>'$.Message.Parts[0].ToolResult.CallID' AS call,
 item_json->>'$.Message.Parts[0].ToolResult.Content[0].Text' AS body
 FROM run_items WHERE run_id=(SELECT work_id FROM previous)
 AND item_json->>'Source'='tool' AND item_json->>'ToolOutcome' IS NOT NULL AND coalesce(json_array_length(item_json,'$.Replaces'),0)=0
 ORDER BY item_seq DESC LIMIT 12
 ), calls AS (
 SELECT r.item_seq,r.outcome,r.effect,r.body,p.value->>'$.ToolCall.Name' AS name
 FROM receipts r JOIN run_items i ON i.run_id=r.run_id AND i.item_seq<r.item_seq AND i.item_json->>'ToolRound'=r.step
 JOIN json_each(i.item_json,'$.Message.Parts') p ON p.value->>'$.ToolCall.ID'=r.call
 WHERE i.item_json->>'Source'='model' AND coalesce(json_array_length(i.item_json,'$.Replaces'),0)=0
 AND coalesce(p.value->>'$.ToolCall.NameInferred',0)=0
 )
 SELECT (SELECT work_id FROM previous),name,outcome,effect,coalesce(CASE WHEN json_valid(body) THEN
 CASE WHEN name='app.build' THEN body->>'build_id'
 WHEN name IN ('subagent.spawn','subagent.send','subagent.close','subagent.list','browser.browse','browser.research') THEN body->>'id' END END,'')
 FROM calls ORDER BY item_seq DESC LIMIT 12`, w.ID, w.SessionID)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (chatdata.RecentAction, error) {
		var a chatdata.RecentAction
		err := row.Scan(&a.RunID, &a.Tool, &a.Status, &a.Effect, &a.ID)
		return a, err
	})
}

// Bind the chosen option to the delivery that offered it, even when another
// task has since asked a question. A selection itself grants no permissions.
func (s *WorkStore) QuickReplyBuild(ctx context.Context, w workdata.Work) (string, error) {
	var id string
	err := s.Pool.QueryRowContext(ctx, `SELECT coalesce((
 SELECT b.payload_json->>'id' FROM active_quick_replies q
 JOIN chat_events e ON e.event_seq=q.event_seq
 JOIN active_work_items pub ON pub.work_id=e.payload_json->>'workId' AND pub.session_id=q.session_id
 JOIN active_work_items child ON child.session_id=q.session_id AND child.metadata_json->>'delegationRecipientId'=pub.parent_work_id
 JOIN work_records b ON b.work_id=child.work_id AND b.domain='app_builder'
 WHERE q.session_id=?1 AND q.response_work_id=?2 AND pub.metadata_json->>'delegationContinuation'=1
 AND child.created_at<=pub.created_at AND child.status='completed'
 AND b.payload_json->>'question' IS NOT NULL AND b.payload_json->>'answer' IS NULL
 ORDER BY child.created_at DESC LIMIT 1),'')`, w.SessionID, w.ID).Scan(&id)
	return id, err
}
