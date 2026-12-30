package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	bc "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestBrowserReturnHTTPContinuesOnceAndPublishesAgain(t *testing.T) {
	s, ctx := sqltest.Database(t)
	other, session := delegationFork(t, s, ctx)
	parent := sqltest.ClaimDelegationFixture(t, s, ctx, submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: session.ID, Text: "Search news"}).ID)
	child, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{ID: recorderr.NewID(), SessionID: session.ID, ParentID: parent.ID, Kind: "subagent", Text: "Search news on this site", DelegationTitle: "核对新闻", DelegationRole: workdata.DelegationBrowser, BrowserBinding: workdata.BrowserBinding{BrowserContext: `{"url":"https://example.com/original"}`}})
	sqltest.Require(t, err)
	child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
	life, cancel := context.WithCancel(ctx)
	manager := browser.New(life, s, &sqltest.BrowserFixture{})
	defer func() { cancel(); manager.Wait() }()
	start, err := manager.OpenApproved(ctx, session.ID, child.ID, recorderr.NewID(), "", "https://example.com", "https://example.com")
	sqltest.Require(t, err)
	sqltest.Require(t, s.Finish(ctx, parent, "Searching", ""))
	api := server.New(s, server.Config{Browser: manager})
	action := func(sid, kind string, revision int64, want int) bc.Run {
		t.Helper()
		b, _ := json.Marshal(bc.Action{Kind: kind, Revision: revision})
		r := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/sessions/"+sid+"/browser-runs/"+start.Run.ID+"/actions", bytes.NewReader(b)).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		api.ServeHTTP(out, r)
		if out.Code != want {
			t.Fatalf("%s: %d: %s", kind, out.Code, out.Body.String())
		}
		var result bc.Result
		if want == http.StatusOK {
			sqltest.Require(t, json.Unmarshal(out.Body.Bytes(), &result))
		}
		return result.Run.Run
	}
	for cycle := 1; cycle <= 2; cycle++ {
		const report = `{"status":"needs_input","reason":"captcha","summary":"Complete the challenge in this window"}`
		sqltest.Require(t, s.Finish(ctx, child, report, "browser_report_needs_input: captcha"))
		registry := toolspkg.New(s, nil, nil, nil, nil, nil)
		list := sqltest.Invoke(registry, ctx, parent, rttool.Call{ToolCall: llm.ToolCall{ID: "list", Name: "subagent.list", Arguments: "{}"}})
		if !strings.Contains(list, `"state":"needs_input"`) || !strings.Contains(list, "Complete the challenge") || strings.Contains(list, "captcha") {
			t.Fatal(list)
		}
		publication := sqltest.AssertDelegationCount(t, s, ctx, parent.ID, cycle)
		// This publication may still be queued when the user returns the browser.
		pending, err := s.BrowserRun(ctx, session.ID, start.Run.ID)
		sqltest.Require(t, err)
		sqltest.Require(t, s.ProjectPendingActivities(ctx))
		var presentation string
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT presentation_json FROM activity_threads WHERE thread_id=?1", parent.ID).Scan(&presentation))
		var thread struct {
			Status string `json:"status"`
			Title  string `json:"status_title"`
		}
		sqltest.Require(t, json.Unmarshal([]byte(presentation), &thread))
		if thread.Status != "running" || thread.Title != "等待用户接管" {
			t.Fatal(presentation)
		}
		action(other.ID, "takeover", pending.Revision, http.StatusNotFound)
		owned := action(session.ID, "takeover", pending.Revision, http.StatusOK)
		returned := action(session.ID, "return", owned.Revision, http.StatusOK)
		if returned.ID != pending.ID || returned.WorkID == child.ID || returned.AwaitingInput || returned.WorkStatus != "queued" {
			t.Fatalf("bad return: %+v", returned)
		}
		action(session.ID, "return", owned.Revision, http.StatusConflict)
		results, err := s.DelegatedResults(ctx, publication)
		sqltest.Require(t, err)
		if len(results) != 1 || results[0].ID != child.ID {
			t.Fatalf("pending publication changed: %+v", results)
		}
		pub := sqltest.ClaimDelegationFixture(t, s, ctx, publication.ID)
		sqltest.Require(t, s.Finish(ctx, pub, "Please take over", ""))
		next := sqltest.ClaimDelegationFixture(t, s, ctx, returned.WorkID)
		if next.DelegationTitle != "核对新闻" || next.ParentID != child.ID || next.DelegationRecipientID != parent.ID || next.BrowserWindowID != pending.ID || next.Text != child.Text || next.BrowserContext == child.BrowserContext && cycle == 1 {
			t.Fatalf("lost continuation context: %+v", next)
		}
		old, err := s.WorkByID(ctx, session.ID, child.ID)
		sqltest.Require(t, err)
		if old.Result != report {
			t.Fatal("old report overwritten")
		}
		if _, err := s.WorkByID(ctx, other.ID, next.ID); !errors.Is(err, recorderr.ErrNotFound) {
			t.Fatal("cross session continuation", err)
		}
		child = next
	}
	sqltest.Require(t, s.Finish(ctx, child, `{"status":"completed","summary":"Verified news"}`, ""))
	last := sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 3)
	results, err := s.DelegatedResults(ctx, last)
	sqltest.Require(t, err)
	if len(results) != 1 || results[0].ID != child.ID || results[0].State != "completed" {
		t.Fatalf("final publication: %+v", results)
	}
}

func TestBrowserReturnDoesNotRestartStoppedOrExpiredTask(t *testing.T) {
	for _, mode := range []string{"stopped", "expired", "archived"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			_, session := delegationFork(t, s, ctx)
			parent := sqltest.ClaimDelegationFixture(t, s, ctx, submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: session.ID, Text: "Browse"}).ID)
			child, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{ID: recorderr.NewID(), SessionID: session.ID, ParentID: parent.ID, Kind: "subagent", Text: "Browse", DelegationRole: workdata.DelegationBrowser})
			sqltest.Require(t, err)
			child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
			run, err := s.CreateBrowserRun(ctx, bc.Run{ID: recorderr.NewID(), SessionID: session.ID, WorkID: child.ID, Status: bc.Ready, Controller: bc.Assistant, Runtime: "cloud", ExpiresAt: time.Now().Add(time.Hour)})
			sqltest.Require(t, err)
			sqltest.Require(t, s.Finish(ctx, parent, "Checking", ""))
			sqltest.Require(t, s.Finish(ctx, child, `{"status":"needs_input","reason":"captcha","summary":"Verify"}`, "browser_report_needs_input: captcha"))
			publication := sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 1)
			pub := sqltest.ClaimDelegationFixture(t, s, ctx, publication.ID)
			sqltest.Require(t, s.Finish(ctx, pub, "Take over", ""))
			run, err = s.BrowserRun(ctx, session.ID, run.ID)
			sqltest.Require(t, err)
			run.Controller, run.Status = bc.User, bc.Ready
			run, err = s.UpdateBrowserRun(ctx, run)
			sqltest.Require(t, err)
			switch mode {
			case "stopped":
				sqltest.Require(t, s.ProjectPendingActivities(ctx))
				sqltest.Require(t, s.StopActivity(ctx, parent.ID))
			case "expired":
				_, err = s.Pool.ExecContext(ctx, "UPDATE browser_runs SET expires_at=?1 WHERE browser_run_id=?2", common.TimeBind(time.Now().Add(-time.Hour)), run.ID)
			case "archived":
				_, err = s.Pool.ExecContext(ctx, "UPDATE sessions SET archived_at=utc_now() WHERE session_id=?1", session.ID)
			}
			sqltest.Require(t, err)
			run.Controller = bc.Assistant
			returned, err := s.UpdateBrowserRun(ctx, run)
			sqltest.Require(t, err)
			if returned.WorkID != child.ID {
				t.Fatalf("restarted %s: %+v", mode, returned)
			}
			var count int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_items WHERE parent_work_id=?1 AND kind='subagent'", child.ID).Scan(&count))
			if count != 0 {
				t.Fatal("unexpected followup", count)
			}
		})
	}
}
