package ideas_test

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/dearsprout/sprout/internal/features/delegation"
	multiagent "github.com/dearsprout/sprout/internal/features/delegation/coordinator"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestIdeaCompletionRealReadbackAndSelection(t *testing.T) {
	for _, kind := range []string{"markdown", ideas.StaticBuild, ideas.DynamicBuild} {
		t.Run(kind, func(t *testing.T) {
			s, owner, id, input := sqltest.CompletionIdeaFixture(t, kind)
			ctx := t.Context()
			execution, err := s.ExecuteIdea(ctx, id, input)
			sqltest.Require(t, err)
			execution = sqltest.CompleteIdeaBuild(t, s, ctx, execution)
			var receipt ideasdata.IdeaCompletionReceipt
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT receipt_json FROM idea_completion_receipts WHERE execution_id=?1`, execution.ID).Scan(common.JsonInto(&receipt)))
			if receipt.Version != 1 || receipt.AppID != execution.App.ID || len(receipt.SelectedItemIDs) == 0 || len(receipt.Checks) < 4 {
				t.Fatalf("missing actual completion proof: %+v", receipt)
			}
			wantMessages := 2
			if kind == ideas.DynamicBuild || kind == ideas.StaticBuild {
				wantMessages = 3
				if receipt.AuditDigest != "reviewed fixture" {
					t.Fatal("missing builder audit")
				}
			}
			if input.Mode == ideasdata.SelectedItems && !reflect.DeepEqual(receipt.SelectedItemIDs, input.ItemIDs) {
				t.Fatal("receipt did not bind selected items")
			}
			var expectedKind string
			switch kind {
			case "markdown":
				expectedKind = "markdown"
			case ideas.StaticBuild:
				expectedKind = "static_resource"
			case ideas.DynamicBuild:
				expectedKind = "dynamic_initial_state"
			}
			found := false
			for _, check := range receipt.Checks {
				if len(check.Digest) != 64 || check.Name == "" {
					t.Fatal("invalid check evidence")
				}
				found = found || check.Kind == expectedKind
			}
			if !found {
				t.Fatal("missing type-specific readback")
			}
			wire, err := json.Marshal(execution)
			sqltest.Require(t, err)
			if strings.Contains(string(wire), "selectedItemIds") || strings.Contains(string(wire), "auditDigest") || strings.Contains(string(wire), "checks") {
				t.Fatal("private completion evidence changed client JSON")
			}
			if _, err = s.Pool.ExecContext(ctx, `UPDATE idea_completion_receipts SET receipt_json='{}' WHERE execution_id=?1`, execution.ID); err == nil {
				t.Fatal("private completion evidence was mutable")
			}
			reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
			sqltest.Require(t, err)
			defer reopened.Close()
			again, err := reopened.ExecuteIdea(ctx, id, input)
			sqltest.Require(t, err)
			if !sqltest.SameCompletionExecution(execution, again) {
				t.Fatal("completion proof broke exact request replay")
			}
			var count int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM idea_completion_receipts`).Scan(&count))
			if count != 1 {
				t.Fatal("replay duplicated proof")
			}
			messages, err := s.Messages(ctx, owner, 100)
			sqltest.Require(t, err)
			if len(messages) != wantMessages {
				t.Fatal("completion emitted duplicate messages")
			}
		})
	}
}

func TestIdeaCompletionFaultsRollbackAllOutputs(t *testing.T) {
	cases := []struct{ name, kind, table, condition, mutation string }{
		{"missing_markdown", "markdown", "session_resources", "NEW.kind='file'", "SELECT RAISE(IGNORE);"},
		{"changed_markdown_bytes", "markdown", "session_resources", "NEW.kind='file'", `UPDATE session_resources SET data_json=json_set(NEW.data,'$.body',json('"tampered"')) WHERE rowid=NEW.rowid;`},
		{"changed_markdown_path", "markdown", "session_resources", "NEW.kind='file'", `UPDATE session_resources SET data_json=json_set(NEW.data,'$.path',json('"other.md"')) WHERE rowid=NEW.rowid;`},
		{"changed_artifact_size", "markdown", "artifacts", "true", `UPDATE artifacts SET content_bytes=NEW.byte_size+1 WHERE rowid=NEW.rowid;`},
		{"unselected_extra_document", "markdown", "session_resources", "NEW.kind='file' AND NEW.resource_id='灵感成果.md'", `INSERT INTO session_resources(session_id,kind,resource_id,data_json) VALUES(NEW.session_id,'file','unselected.md','{"path":"unselected.md","body":"not selected"}');`},
		{"changed_static_resource", ideas.StaticBuild, "session_resources", "NEW.kind='" + transaction.StaticAppVersion + "'", `UPDATE session_resources SET data_json=json_set(NEW.data,'$.publication.title',json('"tampered"')) WHERE rowid=NEW.rowid;`},
		{"missing_static_pointer", ideas.StaticBuild, "session_resources", "NEW.kind='" + transaction.StaticAppCurrent + "'", `SELECT RAISE(IGNORE);`},
		{"changed_dynamic_state", ideas.DynamicBuild, "apps", "true", `UPDATE apps SET state_json='{"tampered":true}' WHERE rowid=NEW.rowid;`},
		{"changed_dynamic_program", ideas.DynamicBuild, "app_publications", "true", `UPDATE app_publications SET program=NEW.program || char(10) || '// tampered' WHERE rowid=NEW.rowid;`},
		{"changed_dynamic_definition", ideas.DynamicBuild, "app_publications", "true", `UPDATE app_publications SET definition_json='{"queries":["other"],"actions":[]}' WHERE rowid=NEW.rowid;`},
		{"changed_execution_selection", "markdown", "idea_executions", "true", `UPDATE idea_executions SET item_ids_json=json_array('compare') WHERE rowid=NEW.rowid;`},
		{"changed_execution_app", "markdown", "idea_executions", "true", `UPDATE idea_executions SET app_title='tampered' WHERE rowid=NEW.rowid;`},
		{"missing_completion_receipt", "markdown", "idea_completion_receipts", "true", `SELECT RAISE(IGNORE);`},
		{"changed_completion_receipt", "markdown", "idea_completion_receipts", "true", `UPDATE idea_completion_receipts SET receipt_json='{}' WHERE rowid=NEW.rowid;`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, owner, id, input := sqltest.CompletionIdeaFixture(t, tc.kind)
			ctx := t.Context()
			timing := "AFTER"
			if tc.mutation == "SELECT RAISE(IGNORE);" {
				timing = "BEFORE"
			}
			_, err := s.Pool.ExecContext(ctx, `CREATE TRIGGER completion_fault `+timing+` INSERT ON `+tc.table+` WHEN `+tc.condition+` BEGIN `+tc.mutation+` END`)
			sqltest.Require(t, err)
			admitted, err := s.ExecuteIdea(ctx, id, input)
			if tc.kind == ideas.StaticBuild || tc.kind == ideas.DynamicBuild {
				sqltest.Require(t, err)
				child, err := s.Claim(ctx, "idea-builder", time.Minute)
				sqltest.Require(t, err)
				if _, err = sqltest.TryPublishIdea(t, s, ctx, child); err == nil {
					t.Fatal("faulted publication succeeded")
				}
				var outputs int
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM session_settings WHERE kind='app')+(SELECT count(*) FROM apps)+(SELECT count(*) FROM idea_completion_receipts)`).Scan(&outputs))
				pending, err := sqltest.ReadIdeaFixture(s, ctx, id, owner, admitted.ID)
				sqltest.Require(t, err)
				if outputs != 0 || pending.Status != ideasdata.Building || pending.App.ID != "" {
					t.Fatal("failed publication leaked outputs")
				}
				_, err = s.Pool.ExecContext(ctx, "DROP TRIGGER completion_fault")
				sqltest.Require(t, err)
				b, err := sqltest.TryPublishIdea(t, s, ctx, child)
				sqltest.Require(t, err)
				sqltest.FinishBuild(t, s, ctx, child, b)
				return
			}
			if err == nil {
				t.Fatal("faulted build reported completion")
			}
			var outputs int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM session_settings WHERE kind='app')+(SELECT count(*) FROM artifacts)+(SELECT count(*) FROM apps)+(SELECT count(*) FROM idea_executions)+(SELECT count(*) FROM idea_completion_receipts)`).Scan(&outputs))
			if outputs != 0 {
				t.Fatalf("failed build leaked %d durable outputs", outputs)
			}
			messages, err := s.Messages(ctx, owner, 100)
			sqltest.Require(t, err)
			if len(messages) != 0 {
				t.Fatal("failed build leaked completion conversation")
			}
			_, err = s.Pool.ExecContext(ctx, `DROP TRIGGER completion_fault`)
			sqltest.Require(t, err)
			execution, err := s.ExecuteIdea(ctx, id, input)
			sqltest.Require(t, err)
			if execution.Status != ideasdata.Completed {
				t.Fatal("same request could not recover after rollback")
			}
		})
	}
}

func TestIdeaCompletionReplayPreservesUserEdits(t *testing.T) {
	s, _, id, input := sqltest.CompletionIdeaFixture(t, "markdown")
	ctx := t.Context()
	execution, err := s.ExecuteIdea(ctx, id, input)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE session_resources SET data_json=json_set(data_json,'$.body',json('"user edited result"')) WHERE session_id=?1 AND kind='file'`, execution.App.ID)
	sqltest.Require(t, err)
	replay, err := s.ExecuteIdea(ctx, id, input)
	sqltest.Require(t, err)
	if !sqltest.SameCompletionExecution(execution, replay) {
		t.Fatal("replay changed receipt")
	}
	var count int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM idea_completion_receipts`).Scan(&count))
	if count != 1 {
		t.Fatal("replay changed completion proof count")
	}
	var body string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT data_json->>'body' FROM session_resources WHERE session_id=?1 AND kind='file'`, execution.App.ID).Scan(&body))
	if body != "user edited result" {
		t.Fatal("replay rewrote user result")
	}
}

func TestIdeaCompletionBuiltInSelectionProof(t *testing.T) {
	for _, selected := range []string{"reading-log", "reflection"} {
		t.Run(selected, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			owner, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			execution, err := s.ExecuteIdea(ctx, "short-story-practice", ideasdata.ExecuteInput{SessionID: owner.ID, RequestID: recorderr.NewID(), Mode: ideasdata.SelectedItems, ItemIDs: []string{selected}})
			sqltest.Require(t, err)
			if execution.Status != ideasdata.Building || execution.App.ID != "" {
				t.Fatal("premature completion", execution)
			}
			execution = sqltest.CompleteIdeaBuild(t, s, ctx, execution)
			pub, err := s.DynamicPublication(ctx, execution.App.ID)
			sqltest.Require(t, err)
			if selected == "reading-log" {
				call := dynamicdata.Call{Name: "add_record", ID: "once", Args: json.RawMessage(`{"story":"短篇","minutes":10,"date":"2026-12-01"}`)}
				for _, want := range []bool{true, false} {
					_, created, err := s.ActOnDynamicApp(ctx, execution.App.ID, pub.Version, call)
					sqltest.Require(t, err)
					if created != want {
						t.Fatal("action replay changed record count")
					}
				}
				reply, err := s.QueryDynamicApp(ctx, execution.App.ID, pub.Version, dynamicdata.Call{Name: "reading_log"})
				sqltest.Require(t, err)
				var log struct{ CompletedSessions, GoalSessions, TotalMinutes int }
				sqltest.Require(t, json.Unmarshal(reply.Data, &log))
				if log.CompletedSessions != 1 || log.GoalSessions != 8 || log.TotalMinutes != 10 {
					t.Fatal(log)
				}
			}
			var receipt ideasdata.IdeaCompletionReceipt
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT receipt_json FROM idea_completion_receipts WHERE execution_id=?1`, execution.ID).Scan(common.JsonInto(&receipt)))
			if !reflect.DeepEqual(receipt.SelectedItemIDs, []string{selected}) {
				t.Fatal("built-in receipt lost selection")
			}
		})
	}
}

func TestIdeaBuilderQuestionAndFailure(t *testing.T) {
	for _, outcome := range []string{"question", "failure", "cancel", "resumeAfterFailure"} {
		t.Run(outcome, func(t *testing.T) {
			s, owner, id, input := sqltest.CompletionIdeaFixture(t, ideas.StaticBuild)
			ctx := t.Context()
			claim := func() workdata.Work {
				w, err := s.Claim(ctx, "idea-worker", time.Minute)
				sqltest.Require(t, err)
				return w
			}
			admitted, err := s.ExecuteIdea(ctx, id, input)
			sqltest.Require(t, err)
			check := func(status string) ideasdata.Execution {
				t.Helper()
				item, err := s.ExecuteIdea(ctx, id, input)
				sqltest.Require(t, err)
				if item.ID != admitted.ID || item.Status != status || item.App.ID != "" {
					t.Fatalf("unexpected execution %+v", item)
				}
				return item
			}
			check(ideasdata.Building)
			next := input
			next.RequestID = recorderr.NewID()
			if _, err = s.ExecuteIdea(ctx, id, next); !errors.Is(err, ideasdata.ErrRecentExecution) {
				t.Fatalf("duplicate allowed: %v", err)
			}
			child := claim()
			b, err := s.LoadAppBuild(ctx, child)
			sqltest.Require(t, err)
			if b.ID != admitted.ID || !b.FromIdea || !strings.Contains(b.Brief.Materials, "保留这项") || strings.Contains(b.Brief.Materials, "排除这项") {
				t.Fatalf("wrong scope %+v", b.Brief)
			}
			changed := b
			changed.FromIdea = false
			if s.SaveAppBuild(ctx, child, changed) == nil {
				t.Fatal("idea restriction was removed")
			}
			if outcome == "cancel" {
				sqltest.Require(t, s.CancelWork(ctx, child.ID))
				check(ideasdata.Failed)
				return
			}
			if outcome == "resumeAfterFailure" {
				coord := multiagent.Coordinator{Store: s, Policy: delegation.Policy{}}
				for range 2 {
					sqltest.Require(t, s.Finish(ctx, child, "未完成", appsdata.ReviewIncompleteReason))
					check(ideasdata.Failed)
					sqltest.Require(t, s.Finish(ctx, claim(), "未发布", ""))
					_, err := s.Submit(ctx, workdata.Submission{SessionID: owner, Kind: "chat", Text: "继续"})
					sqltest.Require(t, err)
					parent := claim()
					next, err := coord.Send(ctx, parent, admitted.ID, recorderr.NewID(), "继续")
					sqltest.Require(t, err)
					if next.TaskID() != admitted.ID || next.PreviousRunID != child.ID {
						t.Fatal("续做串用其他灵感")
					}
					sqltest.Require(t, s.Finish(ctx, parent, "继续搭建。", ""))
					check(ideasdata.Building)
					child = claim()
					b, err := s.LoadAppBuild(ctx, child)
					sqltest.Require(t, err)
					if !b.FromIdea || b.ID != admitted.ID || strings.Contains(b.Brief.Materials, "排除这项") {
						t.Fatal("续做改变勾选范围")
					}
				}
				sqltest.Require(t, s.CancelWork(ctx, child.ID))
				check(ideasdata.Failed)
				return
			}
			if outcome == "failure" {
				sqltest.Require(t, s.Finish(ctx, child, `{"status":"failure","summary":"未能完成"}`, "app_build_failed"))
				check(ideasdata.Failed)
				sqltest.Require(t, s.Finish(ctx, claim(), "未能完成", ""))
				again, err := s.ExecuteIdea(ctx, id, next)
				sqltest.Require(t, err)
				if again.ID == admitted.ID || again.Status != ideasdata.Building {
					t.Fatal("failed build could not be retried")
				}
				sqltest.CompleteIdeaBuild(t, s, ctx, again)
				check(ideasdata.Failed)
				return
			}
			b.Question = &appsdata.Exit{Status: "needs_user_input", Question: "准备哪种清单？", Options: []string{"出行", "居家"}}
			sqltest.Require(t, s.SaveAppBuild(ctx, child, b))
			raw, err := json.Marshal(b.Question)
			sqltest.Require(t, err)
			sqltest.Require(t, s.Finish(ctx, child, string(raw), ""))
			sqltest.Require(t, s.Finish(ctx, claim(), b.Question.Question, ""))
			check(ideasdata.NeedsUserInput)
			if _, err = s.ExecuteIdea(ctx, id, next); !errors.Is(err, ideasdata.ErrRecentExecution) {
				t.Fatalf("pending question lost: %v", err)
			}
			_, err = s.Submit(ctx, workdata.Submission{SessionID: owner, Kind: "chat", Text: "出行"})
			sqltest.Require(t, err)
			parent := claim()
			receipt, err := (multiagent.Coordinator{Store: s, Policy: delegation.Policy{}}).Send(ctx, parent, admitted.ID, recorderr.NewID(), "出行")
			sqltest.Require(t, err)
			if receipt.TaskID() != admitted.ID || receipt.PreviousRunID != admitted.ID {
				t.Fatal("clarification lost its original execution")
			}
			sqltest.Require(t, s.Finish(ctx, parent, "继续搭建。", ""))
			sqltest.CompleteIdeaBuild(t, s, ctx, check(ideasdata.Building))
			var statuses string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT group_concat(state,',') FROM (SELECT payload_json->>'$.data.state' AS state FROM chat_events WHERE event_name='idea.updated' ORDER BY event_seq)`).Scan(&statuses))
			if statuses != "building,needs_user_input,building,completed" {
				t.Fatal(statuses)
			}
		})
	}
}
