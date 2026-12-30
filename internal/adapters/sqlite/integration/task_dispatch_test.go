package integration_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/security/approval"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestBrowserSpecialistReusesAndParksWindow(t *testing.T) {
	s, ctx := sqltest.Database(t)
	foreign, session := delegationFork(t, s, ctx)
	first := submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: session.ID, Text: "Open the site."})
	first = sqltest.ClaimDelegationFixture(t, s, ctx, first.ID)
	run, err := s.CreateBrowserRun(ctx, browsercontract.Run{
		ID: recorderr.NewID(), SessionID: session.ID, WorkID: first.ID, Runtime: "cloud",
		Status: browsercontract.Ready, Controller: browsercontract.Assistant, ExpiresAt: time.Now().Add(time.Hour),
	})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Finish(ctx, first, "Ready.", ""))
	parent := submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: session.ID, Text: "Continue this window."})
	parent = sqltest.ClaimDelegationFixture(t, s, ctx, parent.ID)
	input := workdata.Submission{
		ID: recorderr.NewID(), SessionID: session.ID, Kind: "subagent", ParentID: parent.ID,
		DelegationRole: workdata.DelegationBrowser, BrowserBinding: workdata.BrowserBinding{BrowserWindowID: run.ID}, Text: "PRIVATE BROWSER TASK",
	}
	child, err := sqltest.SubmitDelegation(s, ctx, parent, input)
	sqltest.Require(t, err)
	replayed, err := sqltest.SubmitDelegation(s, ctx, parent, input)
	sqltest.Require(t, err)
	got, err := s.BrowserRun(ctx, session.ID, run.ID)
	sqltest.Require(t, err)
	if got.WorkID != child.ID || got.Revision != run.Revision+1 || replayed.ID != child.ID {
		t.Fatalf("window did not transfer once: %+v", got)
	}
	input.ID = recorderr.NewID()
	if _, err := sqltest.SubmitDelegation(s, ctx, parent, input); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("reassigned a live window: %v", err)
	}
	if _, err := s.WorkByID(ctx, session.ID, input.ID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("failed reassignment kept child: %v", err)
	}
	if _, err := s.BrowserRun(ctx, foreign.ID, run.ID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("foreign session read window: %v", err)
	}
	child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
	input.ID, input.ParentID, input.BrowserWindowID = recorderr.NewID(), child.ID, ""
	input.DelegationRole = ""
	if _, err := sqltest.SubmitDelegation(s, ctx, child, input); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("specialist delegated another task: %v", err)
	}
	action := dispatchApproval(run.ID, "first")
	result, err := sqltest.Authorize(ctx, s, child, action)
	sqltest.Require(t, err)
	if result != permissions.AskUser {
		t.Fatalf("browser specialist approval = %v", result)
	}
	approvals, err := s.Approvals(ctx, session.ID, "", 10)
	sqltest.Require(t, err)
	if len(approvals.Pending) != 1 {
		t.Fatalf("pending approvals = %v", approvals.Pending)
	}
	approval := approvals.Pending[0]
	_, err = s.DecideApproval(ctx, approval.ID, permissions.Decision{
		SessionID: session.ID, Revision: approval.Revision, Decision: permissions.AllowOnce,
	})
	sqltest.Require(t, err)
	child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
	result, err = sqltest.Authorize(ctx, s, child, action)
	sqltest.Require(t, err)
	if result != permissions.Allow {
		t.Fatalf("browser specialist approved action = %v", result)
	}

	got.Status, got.Reason = browsercontract.WaitingForUser, "Sign in on the page."
	got, err = s.UpdateBrowserRun(ctx, got)
	sqltest.Require(t, err)
	parked, err := s.ParkBrowserWork(ctx, child)
	sqltest.Require(t, err)
	if !parked {
		t.Fatal("waiting window kept its worker")
	}
	assistant, err := s.AssistantStatus(ctx, session.ID)
	sqltest.Require(t, err)
	if assistant.RecoveringCount != 0 {
		t.Fatalf("waiting for takeover counted as recovery: %+v", assistant)
	}
	if _, err := s.Claim(ctx, "browser-park-test", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatalf("claimed a parked browser work: %v", err)
	}
	got.Status, got.Controller, got.Reason = browsercontract.Ready, browsercontract.Assistant, ""
	_, err = s.UpdateBrowserRun(ctx, got)
	sqltest.Require(t, err)
	resumed := sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
	if resumed.Generation <= child.Generation || resumed.BrowserWindowID != run.ID {
		t.Fatalf("invalid browser resume: %+v", resumed)
	}
	sqltest.Require(t, s.Finish(ctx, parent, "I’m continuing in the open window.", ""))
	sqltest.Require(t, s.Finish(ctx, resumed, "PRIVATE BROWSER REPORT", ""))
	handoff := sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 1)
	sqltest.Require(t, s.Finish(ctx, sqltest.ClaimDelegationFixture(t, s, ctx, handoff.ID), "Browser task done.", ""))
	assertDelegationPublicPrivacy(t, s, ctx, session.ID, "Browser task done.", "PRIVATE BROWSER TASK", "PRIVATE BROWSER REPORT")
}

func TestTargetedWorkInputFencesApprovalAndPublication(t *testing.T) {
	t.Run("pending", func(t *testing.T) { verifyWorkInputApprovalFence(t, false) })
	t.Run("approved", func(t *testing.T) { verifyWorkInputApprovalFence(t, true) })
}

func verifyWorkInputApprovalFence(t *testing.T, approved bool) {
	t.Helper()
	s, ctx := sqltest.Database(t)
	other, session := delegationFork(t, s, ctx)
	work := submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: session.ID, Text: "Use the initial parameters."})
	work = sqltest.ClaimDelegationFixture(t, s, ctx, work.ID)
	api := server.New(s, server.Config{})
	requestID := recorderr.NewID()
	body := `{"id":"` + requestID + `","targetWorkId":"` + work.ID + `","text":"Use these later parameters."}`
	send := func(sessionID, payload string) int {
		t.Helper()
		out := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/sessions/"+sessionID+"/messages", strings.NewReader(payload))
		request.Header.Set("Content-Type", "application/json")
		api.ServeHTTP(out, request)
		return out.Code
	}
	action := dispatchApproval(recorderr.NewID(), "original")
	decision, err := sqltest.Authorize(ctx, s, work, action)
	sqltest.Require(t, err)
	if decision != permissions.AskUser {
		t.Fatalf("first approval = %v", decision)
	}
	if approved {
		list, err := s.Approvals(ctx, session.ID, "", 10)
		sqltest.Require(t, err)
		if len(list.Pending) != 1 {
			t.Fatalf("unavailable approval = %+v", list)
		}
		a := list.Pending[0]
		_, err = s.DecideApproval(ctx, a.ID, permissions.Decision{
			SessionID: session.ID, Revision: a.Revision, Decision: permissions.AllowOnce,
		})
		sqltest.Require(t, err)
	}
	if got := send(other.ID, body); got != http.StatusNotFound {
		t.Fatalf("cross-session work input HTTP %d", got)
	}
	for range 2 {
		if got := send(session.ID, body); got != http.StatusAccepted {
			t.Fatalf("targeted work input HTTP %d", got)
		}
	}
	if got := send(session.ID, strings.ReplaceAll(body, "later", "different")); got != http.StatusConflict {
		t.Fatalf("same ID with different input HTTP %d", got)
	}
	if _, err := s.Submit(ctx, workdata.Submission{ID: requestID, SessionID: session.ID, Text: "Duplicate"}); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("targeted input reused as normal request: %v", err)
	}
	approvals, err := s.Approvals(ctx, session.ID, "", 10)
	sqltest.Require(t, err)
	if len(approvals.Pending) != 0 || len(approvals.Recent) != 1 || approvals.Recent[0].Status != permissions.Revoked {
		t.Fatalf("old approval remained live: %+v", approvals)
	}
	work = sqltest.ClaimDelegationFixture(t, s, ctx, work.ID)
	if _, err := sqltest.Authorize(ctx, s, work, dispatchApproval(action.WindowID, "racing")); !errors.Is(err, workdata.ErrWorkInputPending) {
		t.Fatalf("racing action was admitted: %v", err)
	}
	if err := s.Finish(ctx, work, "Outdated answer.", ""); !errors.Is(err, workdata.ErrWorkInputPending) {
		t.Fatalf("stale publication: %v", err)
	}
	inputs, err := s.WorkInputs(ctx, work, 0)
	sqltest.Require(t, err)
	if len(inputs) != 1 || inputs[0].Text != "Use these later parameters." {
		t.Fatalf("idempotent inputs = %+v", inputs)
	}
	checkpoint, err := json.Marshal(map[string]any{"version": 1, "toolInFlight": "changed", "workInputSeq": inputs[0].Sequence})
	sqltest.Require(t, err)
	next, err := approval.NewDispatcher(s).PrepareDispatch(ctx, work, dispatchApproval(action.WindowID, "changed"), sqltest.Turn(checkpoint))
	sqltest.Require(t, err)
	if next.Result != permissions.AskUser {
		t.Fatalf("new parameters did not receive a fresh approval: %+v", next)
	}
	messages, err := s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(messages) != 2 || messages[1].Text != inputs[0].Text {
		t.Fatalf("input did not create exactly one chat message: %+v", messages)
	}
}

func dispatchApproval(window, key string) permissions.Action {
	return permissions.Action{
		Key: key, Navigation: true, Name: "browser.manage_windows", WindowID: window, Origin: "https://dispatch-fixture.example",
		Summary: "Open public website", Digest: sha256.Sum256([]byte(key)),
	}
}
