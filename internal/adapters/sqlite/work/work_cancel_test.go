package work_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestCancelReportsAdmittedEffectAndPreservesKnownReceipts(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Cancel an action"})
	sqltest.Require(t, err)
	queued, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "Perform the actions"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "cancelling-agent", time.Minute)
	sqltest.Require(t, err)
	if work.ID != queued.ID {
		t.Fatalf("claimed work %s instead of %s", work.ID, queued.ID)
	}
	const sensitive = "private-argument-sentinel"
	confirmed := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, ID: "provider-id", Name: "cron.create"}, Step: 1}
	unknown := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"text":"` + sensitive + `"}`, ID: confirmed.ID, Name: "browser.act"}, Step: 2}
	cp := sqltest.RunFixture{Version: 1, System: "fixture", Rounds: 1, Pending: []rttool.Call{confirmed},
		Messages: []runagent.Item{runagent.Text("user", work.Text), runagent.Assistant("", []rttool.Call{confirmed}...)}}
	save := func(checkpoint sqltest.RunFixture) json.RawMessage {
		t.Helper()
		body, err := json.Marshal(checkpoint)
		sqltest.Require(t, err)
		sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, body))
		return body
	}
	cp.BeginTool(confirmed.ID, true)
	save(cp)
	cp.ClearTool()
	cp.Pending = nil
	cp.Messages = append(cp.Messages, runagent.ToolResult(confirmed.ID, confirmed.Step, toolresult.ToolCompleted, `{"id":"`+sensitive+`"}`))
	cp.Effects = []string{"cron.create " + sensitive}
	save(cp)
	cp.Rounds = unknown.Step
	cp.Pending = []rttool.Call{unknown}
	cp.Messages = append(cp.Messages, runagent.Assistant("", cp.Pending...))
	cp.BeginTool(unknown.ID, true)
	inFlight := save(cp)

	sqltest.ProjectCancellationActivity(t, s, ctx, work.ID)
	api := server.New(s, server.Config{})
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/api/v1/activity/"+work.ID+"/status", strings.NewReader(`{"status":"stop"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	api.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), work.ID) {
		t.Fatalf("cancel returned %d: %s", response.Code, response.Body.String())
	}
	sqltest.Require(t, s.CancelWork(ctx, work.ID))
	if err := sqltest.CommitFixture(s, ctx, work, inFlight); !errors.Is(err, job.ErrLease) {
		t.Fatalf("former worker rewrote cancelled checkpoint: %v", err)
	}
	if err := s.Finish(ctx, work, "late response", ""); !errors.Is(err, job.ErrLease) {
		t.Fatalf("former worker completed a cancelled turn: %v", err)
	}
	stored, err := s.WorkByID(ctx, session.ID, work.ID)
	sqltest.Require(t, err)
	if stored.State != "cancelled" || stored.Error != "" || strings.Contains(stored.Result, "cron.create") || strings.Contains(stored.Result, "browser.act") || !strings.Contains(stored.Result, "部分操作已经完成") ||
		!strings.Contains(stored.Result, "结果尚未确认") || strings.Contains(stored.Result, sensitive) {
		t.Fatalf("unexpected cancelled work: %+v", stored)
	}
	events, err := s.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	if n := len(events); n < 2 || events[n-1].Type != "work.cancelled" || events[n-2].Type != "message.created" ||
		sqltest.EventMessage(t, events[n-2]).Role != "assistant" || sqltest.EventMessage(t, events[n-2]).Text != stored.Result || strings.Contains(string(events[n-2].Data), "workReport") {
		t.Fatalf("cancellation did not publish a single report before terminal state: %+v", events)
	}
	messages, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(messages) != 2 || messages[1].Role != "assistant" || messages[1].Text != stored.Result {
		t.Fatalf("reopened conversation lost the cancellation report: %+v", messages)
	}
	for _, tc := range []struct {
		call    rttool.Call
		outcome toolresult.Outcome
	}{{confirmed, toolresult.ToolCompleted}, {unknown, toolresult.ToolUnknown}} {
		var callState, receiptState toolresult.Outcome
		var success *bool
		err := s.Pool.QueryRowContext(ctx, `SELECT c.status,o.status,i.is_successful FROM tool_calls c
			JOIN tool_outputs o USING(tool_execution_id) JOIN context_items i USING(tool_output_seq)
		WHERE c.tool_execution_id=?1`, transaction.ToolIdentity(work.ID, tc.call.ID, tc.call.Step)).Scan(&callState, &receiptState, &success)
		sqltest.Require(t, err)
		if callState != tc.outcome || receiptState != tc.outcome || (success == nil) != (tc.outcome == toolresult.ToolUnknown) ||
			(success != nil && !*success) {
			t.Fatalf("tool %s in round %d projected as %s/%s success=%v", tc.call.Name, tc.call.Step, callState, receiptState, success)
		}
	}
	next, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "What was done?"})
	sqltest.Require(t, err)
	t.Cleanup(func() { _ = s.CancelWork(context.WithoutCancel(ctx), next.ID) })
	history, err := s.HistoryForWork(ctx, next, 20)
	sqltest.Require(t, err)
	if len(history) != 2 || history[0].TurnState != "cancelled" || history[1].TurnState != "cancelled_report" ||
		history[1].Text != stored.Result {
		t.Fatalf("next turn lost or duplicated the report: %+v", history)
	}
}

func TestCancelReadOnlyToolDoesNotCreateAReport(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Cancel a read"})
	sqltest.Require(t, err)
	queued, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "Read this file"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "read-only-agent", time.Minute)
	sqltest.Require(t, err)
	if work.ID != queued.ID {
		t.Fatalf("claimed unexpected work %s", work.ID)
	}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, ID: "read", Name: "file_read"}}
	cp := sqltest.RunFixture{Version: 1, System: "fixture", Pending: []rttool.Call{call},
		Messages: []runagent.Item{runagent.Text("user", work.Text)}}
	cp.BeginTool(call.ID, false)
	body, err := json.Marshal(cp)
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, body))
	sqltest.Require(t, s.CancelWork(ctx, work.ID))
	stored, err := s.WorkByID(ctx, session.ID, work.ID)
	sqltest.Require(t, err)
	if stored.Result != "" || stored.State != "cancelled" {
		t.Fatalf("read-only cancellation implied an external effect: %+v", stored)
	}
	messages, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(messages) != 1 || messages[0].Role != "user" {
		t.Fatalf("read-only cancellation added an assistant message: %+v", messages)
	}
}

func TestCancelWhileAwaitingBrowserApprovalDoesNotReportAnEffect(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Cancel an approval request"})
	sqltest.Require(t, err)
	queued, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "Browse a new site"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "cancel-approval-agent", time.Minute)
	sqltest.Require(t, err)
	if work.ID != queued.ID {
		t.Fatalf("claimed unexpected work %s", work.ID)
	}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"action":"open"}`, ID: "open", Name: "browser.manage_windows"}}
	cp := sqltest.RunFixture{Version: 1, System: "fixture", Pending: []rttool.Call{call},
		Messages: []runagent.Item{runagent.Text("user", work.Text)}}
	body, err := json.Marshal(cp)
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, body))
	cp.BeginTool(call.ID, true)
	intent, err := json.Marshal(cp)
	sqltest.Require(t, err)
	action := permissions.Action{Key: "1:open", Name: call.Name, Origin: "https://waiting-for-cancel.example", WindowID: work.ID,
		Digest: sha256.Sum256([]byte(call.ID))}
	authorization, err := approval.NewDispatcher(s).PrepareDispatch(ctx, work, action, sqltest.Turn(intent))
	sqltest.Require(t, err)
	if authorization.Result != permissions.AskUser {
		t.Fatalf("fixture did not park waiting for approval: %+v", authorization)
	}
	sqltest.Require(t, s.CancelWork(ctx, work.ID))
	stored, err := s.WorkByID(ctx, session.ID, work.ID)
	sqltest.Require(t, err)
	if stored.Result != "" || stored.State != "cancelled" {
		t.Fatalf("waiting for approval was reported as an external effect: %+v", stored)
	}
	approvals, err := s.Approvals(ctx, session.ID, "", 10)
	sqltest.Require(t, err)
	if len(approvals.Pending) != 0 || len(approvals.Recent) != 1 || approvals.Recent[0].Status != permissions.Revoked {
		t.Fatalf("cancellation did not revoke the pending approval: %+v", approvals)
	}
}
