package integration_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	browserreportdata "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestBrowserInputQueuesSameWorkAndRecoversWindowBinding(t *testing.T) {
	s, ctx := sqltest.Database(t)
	foreign, room := delegationFork(t, s, ctx)
	parent := sqltest.ClaimDelegationFixture(t, s, ctx, submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: room.ID, Text: "Find today's weather", Model: "fixture"}).ID)
	parentCP, err := json.Marshal(sqltest.RunFixture{Version: 1, System: "test", Messages: []runagent.Item{runagent.Text("user", parent.Text)}})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, parent, parentCP))
	child, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{ID: recorderr.NewID(), SessionID: room.ID, ParentID: parent.ID, Kind: "subagent", Text: "Read weather", DelegationTitle: "查看天气", Model: "fixture", DelegationRole: workdata.DelegationBrowser})
	sqltest.Require(t, err)
	run, err := s.CreateBrowserRun(ctx, browser.Run{ID: recorderr.NewID(), SessionID: room.ID, WorkID: child.ID, Status: browser.Ready, Controller: browser.Assistant, ExpiresAt: time.Now().Add(time.Hour)})
	sqltest.Require(t, err)
	request := recorderr.NewID()
	for range 2 {
		got, err := sqltest.BrowserInput(s, ctx, parent, run.ID, request, "Only the temperature, no extra research")
		sqltest.Require(t, err)
		if got.ID != child.ID {
			t.Fatal("created another child")
		}
	}
	inputs, err := s.WorkInputs(ctx, child, 0)
	sqltest.Require(t, err)
	if len(inputs) != 1 {
		t.Fatalf("inputs=%+v", inputs)
	}
	if _, err = sqltest.BrowserInput(s, ctx, parent, run.ID, request, "changed"); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal(err)
	}
	if _, err = sqltest.DelegationInput(s, ctx, parent, child.ID, recorderr.NewID(), "wrong route"); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatal(err)
	}
	wrong := parent
	wrong.SessionID = foreign.ID
	if _, found, err := sqltest.RecoverBrowser(s, ctx, wrong, request, run.ID, inputs[0].Text); err != nil || found {
		t.Fatal(found, err)
	}
	// Recovery is tied to the accepted request, not the current browser lease.
	run.Controller = browser.User
	_, err = s.UpdateBrowserRun(ctx, run)
	sqltest.Require(t, err)
	got, found, err := sqltest.RecoverBrowser(s, ctx, parent, request, run.ID, inputs[0].Text)
	sqltest.Require(t, err)
	if !found || got.ID != child.ID || got.DelegationTitle != "查看天气" {
		t.Fatal("lost accepted input")
	}
	if _, _, err = sqltest.RecoverBrowser(s, ctx, parent, request, recorderr.NewID(), inputs[0].Text); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal(err)
	}
	if _, err = sqltest.BrowserInput(s, ctx, parent, run.ID, recorderr.NewID(), "take over"); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal(err)
	}
	var children int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_items WHERE metadata_json->>'parentId'=?1 AND kind='subagent'", parent.ID).Scan(&children))
	if children != 1 {
		t.Fatal(children)
	}
	messages, err := s.Messages(ctx, room.ID, 100)
	sqltest.Require(t, err)
	for _, message := range messages {
		if strings.Contains(message.Text, "Only the temperature") {
			t.Fatal("private update leaked to chat")
		}
	}
}

func TestBrowserInputRejectsReportedOrTerminalWork(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, room := delegationFork(t, s, ctx)
	parent := sqltest.ClaimDelegationFixture(t, s, ctx, submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: room.ID, Text: "Read", Model: "fixture"}).ID)
	parentCP, err := json.Marshal(sqltest.RunFixture{Version: 1, System: "test", Messages: []runagent.Item{runagent.Text("user", parent.Text)}})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, parent, parentCP))
	child, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{ID: recorderr.NewID(), SessionID: room.ID, ParentID: parent.ID, Kind: "subagent", Text: "Read", Model: "fixture", DelegationRole: workdata.DelegationBrowser})
	sqltest.Require(t, err)
	child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
	run, err := s.CreateBrowserRun(ctx, browser.Run{ID: recorderr.NewID(), SessionID: room.ID, WorkID: child.ID, Status: browser.Ready, Controller: browser.Assistant, ExpiresAt: time.Now().Add(time.Hour)})
	sqltest.Require(t, err)
	cp := sqltest.RunFixture{Version: 1,
		System:        "test",
		Messages:      []runagent.Item{runagent.Text("user", "Read")},
		BrowserReport: &browserreportdata.Report{Status: browserreportdata.Completed, Summary: "done"},
	}
	raw, err := json.Marshal(cp)
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, child, raw))
	if _, err = sqltest.BrowserInput(s, ctx, parent, run.ID, recorderr.NewID(), "late update"); !errors.Is(err, workdata.ErrBrowserReported) {
		t.Fatal(err)
	}
	cp.BrowserReport = nil
	cp.Messages = append(cp.Messages, runagent.Text("user", "next input"))
	raw, err = json.Marshal(cp)
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, child, raw))
	_, err = s.Pool.ExecContext(ctx, "UPDATE work_items SET status='completed' WHERE work_id=?1", child.ID)
	sqltest.Require(t, err)
	if _, err = sqltest.BrowserInput(s, ctx, parent, run.ID, recorderr.NewID(), "late update"); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal(err)
	}
}

func TestBrowserInputRevokesApprovalAndPreventsOldDispatch(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, room := delegationFork(t, s, ctx)
	parent := sqltest.ClaimDelegationFixture(t, s, ctx, submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: room.ID, Text: "Read", Model: "fixture"}).ID)
	cp := sqltest.RunFixture{Version: 1, System: "fixture", Messages: []runagent.Item{runagent.Text("user", "Read")}}
	raw, err := json.Marshal(cp)
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, parent, raw))
	child, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{ID: recorderr.NewID(), SessionID: room.ID, ParentID: parent.ID, Kind: "subagent", Text: "Read", Model: "fixture", DelegationRole: workdata.DelegationBrowser})
	sqltest.Require(t, err)
	child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
	run, err := s.CreateBrowserRun(ctx, browser.Run{ID: recorderr.NewID(), SessionID: room.ID, WorkID: child.ID, Status: browser.Ready, Controller: browser.Assistant, ExpiresAt: time.Now().Add(time.Hour)})
	sqltest.Require(t, err)
	a := permissions.Action{Key: "1:click", Name: "browser.act", Origin: "https://example.org", WindowID: run.ID, Sensitive: true, Digest: sha256.Sum256([]byte("click"))}
	cp.Pending = []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, ID: "click", Name: "browser.act"}, Step: 1}}
	cp.BeginTool("click", true)
	raw, err = json.Marshal(cp)
	sqltest.Require(t, err)
	result, err := approval.NewDispatcher(s).PrepareDispatch(ctx, child, a, sqltest.Turn(raw))
	sqltest.Require(t, err)
	if result.Result != permissions.AskUser {
		t.Fatal(result)
	}
	registry := toolspkg.New(s, nil, nil, nil, nil, nil)
	list := sqltest.Invoke(registry, ctx, parent, rttool.Call{ToolCall: llm.ToolCall{ID: "list", Name: "subagent.list", Arguments: "{}"}})
	if !strings.Contains(list, `"state":"awaiting_approval"`) || strings.Contains(list, "waitingApprovalId") {
		t.Fatal(list)
	}
	_, err = sqltest.BrowserInput(s, ctx, parent, run.ID, recorderr.NewID(), "Read only, don't submit")
	sqltest.Require(t, err)
	var status string
	var superseded bool
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT status,is_superseded_by_work_input FROM approvals WHERE work_id=?1", child.ID).Scan(&status, &superseded))
	if status != "revoked" || !superseded {
		t.Fatal(status, superseded)
	}
	// Authorizing any new action from a checkpoint that has not consumed the
	// queued input is rejected before touching the page.
	child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
	a.Key = "2:click"
	cp.Pending = []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{Arguments: `{}`, ID: "click2", Name: "browser.act"}, Step: 2}}
	cp.BeginTool("click2", true)
	raw, err = json.Marshal(cp)
	sqltest.Require(t, err)
	if _, err = approval.NewDispatcher(s).PrepareDispatch(ctx, child, a, sqltest.Turn(raw)); !errors.Is(err, workdata.ErrWorkInputPending) {
		t.Fatal(err)
	}
}
