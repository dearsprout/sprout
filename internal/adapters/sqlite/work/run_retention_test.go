package work_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestRetentionPreservesChatActivityAndRecovery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	room, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "保留"})
	sqltest.Require(t, err)
	submit := func(text string) workdata.Work {
		t.Helper()
		w, err := s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: text})
		sqltest.Require(t, err)
		return sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
	}
	turn := func(text, answer string) workdata.Work {
		t.Helper()
		w := submit(text)
		sqltest.PinPrompts(t, s, w)
		call := tool.Call{Step: 1, ToolCall: llm.ToolCall{ID: "receipt", Name: "file.read", Arguments: `{"path":"report.md"}`}}
		trace := sqltest.RunFixture{Messages: []agent.Item{agent.Assistant("", call)}, Pending: []tool.Call{call}, Rounds: 1}
		trace.BeginTool("receipt", false)
		sqltest.Require(t, sqltest.RecordTrace(s, ctx, w, trace))
		result, err := json.Marshal(tool.Result{Status: "completed", Text: "details", Effect: "saved"})
		sqltest.Require(t, err)
		_, err = s.Pool.Exec("INSERT INTO run_call_receipts VALUES(?,1,'receipt',?,1,0,?)", w.ID, common.CallBinding(call), string(result))
		sqltest.Require(t, err)
		trace.ClearTool()
		trace.Pending = nil
		trace.Messages = append(trace.Messages, agent.ToolResult("receipt", 1, toolresult.ToolCompleted, "details"))
		trace.Final = answer
		sqltest.Require(t, sqltest.RecordTrace(s, ctx, w, trace))
		sqltest.Require(t, s.Finish(ctx, w, answer, ""))
		return w
	}
	first := turn("一", "第一稿")
	last := turn("二", "第二稿")
	current := submit("三")
	sqltest.PinPrompts(t, s, current)
	sqltest.Require(t, sqltest.RecordTrace(s, ctx, current, sqltest.RunFixture{Messages: []agent.Item{agent.Text("user", "active")}}))
	sqltest.Require(t, s.ProjectPendingActivities(ctx))
	view := func() []byte {
		t.Helper()
		h, err := s.HistoryForWork(ctx, current, 100)
		sqltest.Require(t, err)
		a, err := s.RecentActions(ctx, current)
		sqltest.Require(t, err)
		d, err := s.Activity(ctx, first.ID)
		sqltest.Require(t, err)
		events, err := s.Events(ctx, room.ID, 0, 100)
		sqltest.Require(t, err)
		if len(h) < 4 || len(a) != 1 || a[0].RunID != last.ID || len(d.Details.Actions) == 0 {
			t.Fatal("incomplete projection fixture")
		}
		raw, err := json.Marshal([]any{h, a, d, events})
		sqltest.Require(t, err)
		return raw
	}
	before := view()
	lookup := func(id, text string) {
		t.Helper()
		call := tool.Call{RunID: id, Step: 1, ToolCall: llm.ToolCall{ID: "receipt", Name: "file.read", Arguments: `{"path":"report.md"}`}}
		result, found, err := (sqlite.Receipts{Store: s}).Lookup(ctx, call)
		if err != nil || !found || result.Status != "completed" || result.Effect != "saved" || result.Text != text {
			t.Fatal("receipt changed", result, found, err)
		}
	}
	lookup(first.ID, "details")
	compacted, err := s.CompactCallReceipts(ctx, time.Now())
	sqltest.Require(t, err)
	if compacted != 2 || !bytes.Equal(before, view()) {
		t.Fatal("compaction changed recent actions or activity", compacted)
	}
	lookup(first.ID, "details")
	lookup(last.ID, "details")
	now := time.Now().Add(31 * 24 * time.Hour)
	n, err := s.PruneRunItems(ctx, now)
	sqltest.Require(t, err)
	if n != 2 || !bytes.Equal(before, view()) {
		t.Fatalf("removed %d or changed projection", n)
	}
	cp, items, _, err := s.Load(ctx, first.ID)
	sqltest.Require(t, err)
	if cp.ItemSeq != 3 || len(items) != 1 || items[0].Seq != cp.FinalSeq || items[0].Text() != "第一稿" {
		t.Fatal("final missing")
	}
	old, err := s.WorkByID(ctx, room.ID, first.ID)
	sqltest.Require(t, err)
	if old.Resume == nil || len(old.Resume.Items) != 1 {
		t.Fatal("terminal work replay failed")
	}
	n, err = s.PruneRunItems(ctx, now)
	sqltest.Require(t, err)
	if n != 0 {
		t.Fatal("non-idempotent sweep")
	}
	_, err = s.Pool.Exec("UPDATE work_executions SET lease_expires_at=datetime('now','-1 hour') WHERE work_id=?", current.ID)
	sqltest.Require(t, err)
	s.Close()
	s, err = sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer s.Close()
	sqltest.Require(t, s.Migrate(ctx))
	if !bytes.Equal(before, view()) {
		t.Fatal("projection changed on reopen")
	}
	lookup(first.ID, "")
	lookup(last.ID, "details")
	recovered, err := s.Claim(ctx, "restart", time.Minute)
	sqltest.Require(t, err)
	if recovered.ID != current.ID || recovered.Resume == nil || len(recovered.Resume.Items) != 1 || recovered.Resume.Items[0].Text() != "active" {
		t.Fatal("lost active work")
	}
	sqltest.Require(t, s.Finish(ctx, recovered, "完成", ""))
	sqltest.Require(t, s.DeleteSession(ctx, room.ID))
	sqltest.Require(t, s.ResetUserState(ctx))
	var clean bool
	sqltest.Require(t, s.Pool.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM pragma_foreign_key_check)
 AND NOT EXISTS(SELECT 1 FROM prompt_fragments) AND NOT EXISTS(SELECT 1 FROM run_items)
 AND NOT EXISTS(SELECT 1 FROM run_cursors)`).Scan(&clean))
	if !clean {
		t.Fatal("cleanup left references")
	}
}

func TestRetentionBoundariesAndPendingDependencies(t *testing.T) {
	s, ctx := sqltest.Database(t)
	room, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	now := time.Now().UTC()
	old := common.TimeBind(now.Add(-31 * 24 * time.Hour))
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := s.Pool.ExecContext(ctx, q, args...)
		sqltest.Require(t, err)
	}
	add := func(id string) {
		t.Helper()
		_, err := s.Submit(ctx, workdata.Submission{ID: id, SessionID: room.ID, Kind: "research", Text: "fixture"})
		sqltest.Require(t, err)
		exec("UPDATE work_items SET status='completed',phase='terminal',terminalized_at=? WHERE work_id=?", old, id)
		// Deliberately unrelated IDs: only the cursor can identify the owner.
		exec("INSERT INTO run_cursors VALUES('stage/'||?1,?1,1,'{\"ItemSeq\":1}')", id)
		exec("INSERT INTO run_items VALUES('stage/'||?,1,'{\"Seq\":1}')", id)
	}
	for _, id := range []string{"old", "failed", "cancelled", "edge", "new", "missing", "running", "parent", "continuation", "approval", "receipt", "process", "restart", "external", "retired", "connector", "delivery", "scheduled", "delegated", "builder"} {
		add(id)
	}
	exec("UPDATE work_items SET status=work_id WHERE work_id IN ('failed','cancelled')")
	exec("UPDATE work_items SET terminalized_at=? WHERE work_id='edge'", common.TimeBind(now.Add(-30*24*time.Hour)))
	exec("UPDATE work_items SET terminalized_at=? WHERE work_id='new'", common.TimeBind(now.Add(-29*24*time.Hour)))
	exec("UPDATE work_items SET terminalized_at=NULL WHERE work_id='missing'")
	exec(`UPDATE work_items SET status='running',parent_work_id='parent',metadata_json='{"previousRunId":"continuation"}' WHERE work_id='running'`)
	exec(`INSERT INTO approvals(approval_id,work_id,session_id,action_key,action_sha256,action_name,origin,summary,expires_at,category,scope_id)
 VALUES('a','approval',?,'call',lower(hex(zeroblob(32))),'process.exec','local','request',datetime('now','+1 hour'),'exec','exec')`, room.ID)
	exec("INSERT INTO run_call_receipts VALUES('stage/receipt',1,'call',lower(hex(zeroblob(32))),1,0,NULL)")
	exec(`INSERT INTO process_receipts(action_id,work_id,session_id,agent_id,call_id,step_seq,process_id)
 VALUES('cmd','process',?,'agent','call',1,lower(hex(zeroblob(32))))`, room.ID)
	exec("INSERT INTO restart_checkpoints(agent_id,kind,created_at,updated_at,work_id) VALUES('worker','local',utc_now(),utc_now(),'restart')")
	exec(`INSERT INTO external_threads(runtime_id,model_id,thread_id,session_id,run_id,is_bound)
 VALUES('ext','model','active',?1,'stage/external',1),('ext','model','old',?1,'stage/retired',0)`, room.ID)
	exec("INSERT INTO connector_waits VALUES('connector','setup','setup',datetime('now','+1 hour'))")
	exec("INSERT INTO jobs(job_id,schedule_kind,schedule_expression) VALUES('job','once','expr')")
	exec(`INSERT INTO job_runs(job_run_id,job_id,request_id,scheduled_at,status)
 VALUES('sched','job','scheduled','2026-01-01 00:00:00.000000000+00:00','succeeded')`)
	exec(`INSERT INTO deliveries(delivery_id,job_id,source_run_id,payload_json,status,next_attempt_at,created_at,updated_at)
 VALUES('direct','','delivery','{}','pending',utc_now(),utc_now(),utc_now()),('sched','job','sched','{}','pending',utc_now(),utc_now(),utc_now())`)
	exec("UPDATE work_items SET kind='subagent' WHERE work_id IN ('delegated','builder')")
	exec(`UPDATE work_items SET metadata_json='{"delegationRole":"app_builder"}' WHERE work_id='builder'`)
	exec(`INSERT INTO work_records VALUES('builder','app_builder','{"question":"clarify"}')`)
	n, err := s.PruneRunItems(ctx, now)
	sqltest.Require(t, err)
	var gone string
	sqltest.Require(t, s.Pool.QueryRow(`SELECT group_concat(work_id,',' ORDER BY work_id) FROM run_cursors c
 WHERE NOT EXISTS(SELECT 1 FROM run_items i WHERE i.run_id=c.run_id)`).Scan(&gone))
	if n != 4 || gone != "cancelled,failed,old,retired" {
		t.Fatalf("removed %d from %s", n, gone)
	}
}

func TestRetentionResumesAfterInterruptedBatch(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	w, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "research", Text: "fixture"})
	sqltest.Require(t, err)
	w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
	items := make([]agent.Item, 320)
	for i := range items {
		items[i] = agent.Text("user", "test")
	}
	items[25] = agent.Assistant("pinned")
	sqltest.Require(t, sqltest.RecordTrace(s, ctx, w, sqltest.RunFixture{Messages: items}))
	sqltest.Require(t, s.Finish(ctx, w, "", "failed"))
	_, err = s.Pool.Exec(`UPDATE run_cursors SET cursor_json=json_set(cursor_json,'$.FinalSeq',26);
 CREATE TRIGGER interrupt_batch BEFORE DELETE ON run_items WHEN OLD.item_seq=200
 BEGIN SELECT RAISE(ABORT,'interrupt'); END`)
	sqltest.Require(t, err)
	now := time.Now().Add(31 * 24 * time.Hour)
	n, err := s.PruneRunItems(ctx, now)
	if err == nil || n != 128 {
		t.Fatalf("expected one committed batch: n=%d err=%v", n, err)
	}
	_, remaining, _, err := s.Load(ctx, w.ID)
	sqltest.Require(t, err)
	if len(remaining) != 320-128 || remaining[0].Seq != 26 {
		t.Fatal("partial prefix invalid")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = s.PruneRunItems(cancelled, now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	_, err = s.Pool.Exec("DROP TRIGGER interrupt_batch")
	sqltest.Require(t, err)
	m, err := s.PruneRunItems(ctx, now)
	sqltest.Require(t, err)
	if n+m != 319 {
		t.Fatal(n, m)
	}
	_, remaining, _, err = s.Load(ctx, w.ID)
	sqltest.Require(t, err)
	if len(remaining) != 1 || remaining[0].Text() != "pinned" {
		t.Fatal("lost pinned item")
	}
	// Exercise the same cardinality check that will run at the next upgrade.
	sqltest.Require(t, s.Migrate(ctx))
	_, err = s.Pool.Exec("DELETE FROM run_items")
	sqltest.Require(t, err)
	if _, _, _, err = s.Load(ctx, w.ID); err == nil {
		t.Fatal("accepted unrelated data loss")
	}
}

func TestRetentionKeepsPausedPredecessorAndFork(t *testing.T) {
	s, ctx := sqltest.Database(t)
	room, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	turn := func(text string) workdata.Work {
		t.Helper()
		w, err := s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: text})
		sqltest.Require(t, err)
		w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
		sqltest.Require(t, sqltest.RecordTrace(s, ctx, w, sqltest.RunFixture{Messages: []agent.Item{agent.Text("user", text)}, Final: text + "回复"}))
		sqltest.Require(t, s.Finish(ctx, w, text+"回复", ""))
		return w
	}
	first := turn("起始")
	fork, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: room.ID})
	sqltest.Require(t, err)
	before, err := s.Messages(ctx, fork.ID, 100)
	sqltest.Require(t, err)
	prev := turn("前一轮")
	paused, err := s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: "暂停"})
	sqltest.Require(t, err)
	_, err = s.Pool.Exec(`UPDATE work_items SET phase='model_paused', metadata_json=json_set(metadata_json,'$.scheduled',1), priority=-1 WHERE work_id=?`, paused.ID)
	sqltest.Require(t, err)
	last := turn("新一轮")
	n, err := s.PruneRunItems(ctx, time.Now().Add(31*24*time.Hour))
	sqltest.Require(t, err)
	after, err := s.Messages(ctx, fork.ID, 100)
	sqltest.Require(t, err)
	a, err := json.Marshal(before)
	sqltest.Require(t, err)
	b, err := json.Marshal(after)
	sqltest.Require(t, err)
	if n != 1 || len(before) != 2 || !bytes.Equal(a, b) {
		t.Fatalf("removed %d or changed fork prefix", n)
	}
	for id, want := range map[string]int{first.ID: 1, prev.ID: 2, last.ID: 2} {
		_, items, _, err := s.Load(ctx, id)
		sqltest.Require(t, err)
		if len(items) != want {
			t.Fatalf("run %s retained %d, want %d", id, len(items), want)
		}
	}
}
