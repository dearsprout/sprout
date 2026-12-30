package integration_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	browserreportdata "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestBrowserReportPrivateDurableSettlement(t *testing.T) {
	for _, status := range []string{browserreportdata.Completed, browserreportdata.NeedsInput, browserreportdata.Blocked} {
		t.Run(status, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			source, fork := delegationFork(t, s, ctx)
			parent := submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: fork.ID, Model: "fixture", Text: "Check a page"})
			parent = sqltest.ClaimDelegationFixture(t, s, ctx, parent.ID)
			child, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{ID: recorderr.NewID(), SessionID: fork.ID, ParentID: parent.ID, Kind: "subagent", Model: "fixture", Text: "PRIVATE-OBJECTIVE", DelegationRole: workdata.DelegationBrowser})
			sqltest.Require(t, err)
			child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
			sqltest.PinPrompts(t, s, child)
			report := browserreportdata.Report{Status: status, Summary: "PRIVATE-REPORT"}
			failure, terminal := "", "completed"
			if status == browserreportdata.NeedsInput {
				report.Reason = "sign_in"
			}
			if status != browserreportdata.Completed {
				failure, terminal = "browser_report_"+status, "failed"
			}
			cp := sqltest.RunFixture{Version: 1,
				System:        "fixture",
				Messages:      []runagent.Item{runagent.Text("user", child.Text)},
				BrowserReport: &report,
			}
			raw, err := json.Marshal(cp)
			sqltest.Require(t, err)
			sqltest.Require(t, sqltest.CommitFixture(s, ctx, child, raw))
			body, err := json.Marshal(report)
			sqltest.Require(t, err)
			// Input arriving after the report checkpoint must prevent settlement,
			// including reports that request input or declare a blockage.
			_, err = s.SubmitWorkInput(ctx, fork.ID, child.ID, recorderr.NewID(), "New user input")
			sqltest.Require(t, err)
			if err := s.Finish(ctx, child, string(body), failure); !errors.Is(err, workdata.ErrWorkInputPending) {
				t.Fatalf("late input lost: %v", err)
			}
			cp.WorkInputSeq = 1
			raw, err = json.Marshal(cp)
			sqltest.Require(t, err)
			sqltest.Require(t, sqltest.CommitFixture(s, ctx, child, raw))
			sqltest.ExpireDelegationLease(t, s, ctx, child.ID)
			reclaimed := sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
			decoded, err := sqltest.ReadTrace(reclaimed.Resume)
			sqltest.Require(t, err)
			if decoded.BrowserReport == nil || decoded.BrowserReport.Status != status {
				t.Fatal("report lost across lease recovery")
			}
			if err := s.Finish(ctx, child, string(body), failure); !errors.Is(err, job.ErrLease) {
				t.Fatalf("stale claim settled: %v", err)
			}
			sqltest.Require(t, s.Finish(ctx, parent, "Checking.", ""))
			sqltest.Require(t, s.Finish(ctx, reclaimed, string(body), failure))
			next := sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 1)
			results, err := s.DelegatedResults(ctx, next)
			sqltest.Require(t, err)
			if len(results) != 1 || results[0].Result != string(body) || results[0].State != terminal {
				t.Fatalf("result=%+v", results)
			}
			if err := s.Finish(ctx, reclaimed, string(body), failure); !errors.Is(err, job.ErrLease) {
				t.Fatalf("report replayed: %v", err)
			}
			sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 1)
			if _, err := s.WorkByID(ctx, source.ID, child.ID); !errors.Is(err, recorderr.ErrNotFound) {
				t.Fatalf("cross-session report: %v", err)
			}
			assertDelegationPublicPrivacy(t, s, ctx, fork.ID, "Checking.", "PRIVATE-OBJECTIVE", "PRIVATE-REPORT")
		})
	}
}

func TestNeedsInputReportRetainsWindowAndRebindsAfterAnswer(t *testing.T) {
	for _, reason := range []string{"decision", "captcha"} {
		t.Run(reason, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			_, session := delegationFork(t, s, ctx)
			parent := sqltest.ClaimDelegationFixture(t, s, ctx, submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: session.ID, Text: "Browse"}).ID)
			child, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{ID: recorderr.NewID(), SessionID: session.ID, ParentID: parent.ID, Kind: "subagent", Text: "Browse", DelegationRole: workdata.DelegationBrowser})
			sqltest.Require(t, err)
			child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
			run, err := s.CreateBrowserRun(ctx, browsercontract.Run{ID: recorderr.NewID(), SessionID: session.ID, WorkID: child.ID, Status: browsercontract.Ready, Controller: browsercontract.Assistant, Runtime: "cloud", ExpiresAt: time.Now().Add(time.Hour)})
			sqltest.Require(t, err)
			sqltest.Require(t, s.Finish(ctx, child, `{"status":"needs_input","summary":"User input required","reason":"`+reason+`"}`, "browser_report_needs_input"))
			got, err := s.BrowserRun(ctx, session.ID, run.ID)
			sqltest.Require(t, err)
			if !got.AwaitingInput || got.Status != browsercontract.WaitingForUser || got.Controller != browsercontract.Assistant {
				t.Fatal(got)
			}
			input := workdata.Submission{ID: recorderr.NewID(), SessionID: session.ID, ParentID: parent.ID, Kind: "subagent", Text: "Choose second", DelegationRole: workdata.DelegationBrowser, BrowserBinding: workdata.BrowserBinding{BrowserWindowID: run.ID}}
			// User-owned windows cannot be stolen even if the previous planner ended.
			got.Controller, got.Status = browsercontract.User, browsercontract.Ready
			got, err = s.UpdateBrowserRun(ctx, got)
			sqltest.Require(t, err)
			if _, err = sqltest.SubmitDelegation(s, ctx, parent, input); !errors.Is(err, recorderr.ErrConflict) {
				t.Fatal("stole user control", err)
			}
			got.Controller = browsercontract.Assistant
			got, err = s.UpdateBrowserRun(ctx, got)
			sqltest.Require(t, err)
			next, err := s.WorkByID(ctx, session.ID, got.WorkID)
			sqltest.Require(t, err)
			if next.ID == child.ID || next.ParentID != child.ID || next.BrowserWindowID != run.ID || next.State != "queued" {
				t.Fatalf("return did not continue planner: %+v", next)
			}
			if _, err = sqltest.SubmitDelegation(s, ctx, parent, input); !errors.Is(err, recorderr.ErrConflict) {
				t.Fatal("duplicate planner after return", err)
			}
			got, err = s.BrowserRun(ctx, session.ID, run.ID)
			sqltest.Require(t, err)
			if got.WorkID != next.ID || got.Status != browsercontract.Ready || got.AwaitingInput {
				t.Fatal(got)
			}

		})
	}
}
