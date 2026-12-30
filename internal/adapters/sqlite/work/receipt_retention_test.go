package work_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestCompactReceiptsOnlyMatchingSettledCalls(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	w, err := s.Submit(ctx, work.Submission{SessionID: sid, Kind: "subagent", Text: "run"})
	sqltest.Require(t, err)
	w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
	var items []agent.Item
	call := func(step int) tool.Call {
		return tool.Call{RunID: w.ID, Step: step, ToolCall: llm.ToolCall{ID: "same", Name: "file.write", Arguments: "{}"}}
	}
	body := func(step int) string { return fmt.Sprintf(`{"n":%d,"正文":"引用\"和换行\n"}`, step) }
	for step := 1; step <= 70; step++ {
		items = append(items, agent.Assistant("", call(step)), agent.ToolResult("same", step, toolresult.ToolCompleted, body(step)))
	}
	sqltest.Require(t, sqltest.RecordTrace(s, ctx, w, sqltest.RunFixture{Messages: items, Rounds: 70}))
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := s.Pool.ExecContext(ctx, q, args...)
		sqltest.Require(t, err)
	}
	for step := 1; step <= 71; step++ {
		r := tool.Result{Status: "completed", Text: body(step), Effect: "saved", Retain: true, Trusted: true, LoadedNamespace: "file"}
		if step == 1 {
			r.EvidenceDigest = "proof"
		}
		if step == 2 {
			r.Text = "divergent"
		}
		raw, err := json.Marshal(r)
		sqltest.Require(t, err)
		exec("INSERT INTO run_call_receipts VALUES(?,?,'same',?,1,1,?)", w.ID, step, common.CallBinding(call(step)), string(raw))
	}
	sweep := func(want int64) {
		t.Helper()
		n, err := s.CompactCallReceipts(ctx, time.Now())
		if err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	sweep(0)
	sqltest.Require(t, s.Finish(ctx, w, "finished", ""))
	exec("INSERT INTO run_cursors VALUES('separate',?,0,'{}')", w.ID)
	exec("INSERT INTO run_call_receipts VALUES('separate',1,'open',lower(hex(zeroblob(32))),1,0,NULL)")
	sweep(0)
	exec("UPDATE run_call_receipts SET result_json='{}' WHERE run_id='separate'")
	exec("INSERT INTO restart_checkpoints(agent_id,kind,created_at,updated_at,work_id) VALUES('worker','local',1,1,?)", w.ID)
	sweep(0)
	exec("DELETE FROM restart_checkpoints WHERE work_id=?", w.ID)
	// A resumable task reads its previous log, even after the receipt
	// and log retention jobs have both run.
	next := work.Work{Submission: work.Submission{ID: "next", SessionID: sid, Kind: "subagent", PreviousRunID: w.ID, DelegationTaskID: w.ID}}
	memory := func() string {
		v, err := work.ResumeContext(ctx, s, next, nil)
		sqltest.Require(t, err)
		return v.Text()
	}
	before := memory()
	if !strings.Contains(before, "file.write") {
		t.Fatal("missing tool history")
	}
	sweep(68)
	sweep(0)
	var compact, full int
	sqltest.Require(t, s.Pool.QueryRow(`SELECT count(result_json->>'TextSeq'),count(result_json->>'Text') FROM run_call_receipts WHERE run_id=?`, w.ID).Scan(&compact, &full))
	if compact != 68 || full != 3 {
		t.Fatal(compact, full)
	}
	for _, step := range []int{1, 2, 3, 65, 70, 71} {
		got, found, err := (sqlite.Receipts{Store: s}).Lookup(ctx, call(step))
		want := body(step)
		if step == 2 {
			want = "divergent"
		}
		if err != nil || !found || got.Text != want || !got.Retain || !got.Trusted || got.Effect != "saved" || got.LoadedNamespace != "file" {
			t.Fatal(step, got, err)
		}
	}
	n, err := s.PruneRunItems(ctx, time.Now().Add(31*24*time.Hour))
	if err != nil || n != 0 || memory() != before {
		t.Fatal("changed delegated context", n, err)
	}
}
