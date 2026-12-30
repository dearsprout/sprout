package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/watchers"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	security "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type scriptHost struct{ file, ran string }

func (h *scriptHost) ReadScript(string) (string, error) { return h.file, nil }
func (h *scriptHost) RunScript(_ context.Context, w data.Watcher, _ []byte) (data.ScriptOutput, error) {
	h.ran = w.Script
	code := 0
	return data.ScriptOutput{ExitCode: &code, Stdout: []byte(`{"status":"silent"}`)}, nil
}

func TestWatcherApproval(t *testing.T) {
	for _, level := range []string{"ask", "auto", "full", "changed"} {
		t.Run(level, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			if level != "changed" {
				_, err = s.Pool.ExecContext(ctx, "UPDATE permission_policy SET level=?", level)
				sqltest.Require(t, err)
			}
			_, err = s.Submit(ctx, work.Submission{SessionID: session.ID, Text: "check for changes"})
			sqltest.Require(t, err)
			w, err := s.Claim(ctx, "watcher", time.Minute)
			sqltest.Require(t, err)
			host := &scriptHost{file: "echo original"}
			svc := &watchers.Service{Host: host, Store: s}
			registry := tools.New(s, nil, nil, nil, nil, nil, tools.WithWatchers(svc))
			call := tool.Call{Step: 1, ToolCall: llm.ToolCall{ID: "cmd", Name: "watcher.create", Arguments: `{"name":"check","prompt":"alert","script_path":"watch.sh"}`}}
			action, needs, err := registry.ApprovalFor(ctx, w, 1, call)
			sqltest.Require(t, err)
			if !needs || !strings.Contains(action.Summary, host.file) || !strings.Contains(action.Summary, "300 秒") || !strings.Contains(action.Summary, "会在后台反复运行") {
				t.Fatal(action)
			}
			config := security.DefaultSecurityConfig().Approval
			config.Model.Enabled = true
			reviews := 0
			auth := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{User: func(ctx context.Context, in p.UserReview) (p.Result, error) {
				reviews++
				if in.Operation != action.Summary {
					t.Error("review changed")
				}
				return p.Allow, nil
			}}, config)
			cp := sqltest.Turn(json.RawMessage(`{"toolInFlight":"cmd"}`))
			cp.Pending, cp.PendingStep = []llm.ToolCall{call.ToolCall}, call.Step
			result, err := auth.PrepareDispatch(ctx, w, action, cp)
			sqltest.Require(t, err)
			if level == "ask" {
				if result.Result != p.AskUser {
					t.Fatal(result)
				}
				list, err := s.Approvals(ctx, w.SessionID, "", 10)
				sqltest.Require(t, err)
				if len(list.Pending) != 1 || list.Pending[0].Summary != action.Summary {
					t.Fatal(list)
				}
				a := list.Pending[0]
				_, err = s.DecideApproval(ctx, a.ID, p.Decision{SessionID: w.SessionID, Decision: p.AllowOnce, Revision: a.Revision})
				sqltest.Require(t, err)
				w, err = s.Claim(ctx, "resume", time.Minute)
				sqltest.Require(t, err)
				result, err = auth.PrepareDispatch(ctx, w, action, cp)
				sqltest.Require(t, err)
			}
			if result.Result != p.Allow || (level == "ask" || level == "full") != (reviews == 0) {
				t.Fatal(result, reviews)
			}
			action.Approval, action.ModelReviewID, action.FullApproved = result.Approval, result.ModelReviewID, result.FullApproved
			if level == "changed" {
				host.file = "echo changed"
			}
			got := sqltest.InvokeAuthorized(registry, ctx, w, call, action)
			if level == "changed" {
				if got.Outcome == toolresult.ToolCompleted || host.ran != "" {
					t.Fatal("unreviewed script executed", got)
				}
				return
			}
			if got.Outcome != toolresult.ToolCompleted || host.ran != "echo original" {
				t.Fatal(got)
			}
			if replay := sqltest.InvokeAuthorized(registry, ctx, w, call, action); replay.Outcome == toolresult.ToolCompleted {
				t.Fatal("reused review")
			}
			var created data.Watcher
			sqltest.Require(t, json.Unmarshal([]byte(got.Content), &created))
			host.file = "echo changed"
			call.Name = "watcher.update"
			call.Arguments = fmt.Sprintf(`{"id":%q,"script_path":"watch.sh"}`, created.ID)
			update, needs, err := registry.ApprovalFor(ctx, w, 1, call)
			sqltest.Require(t, err)
			if !needs || update.Digest == action.Digest || !strings.Contains(update.Summary, host.file) {
				t.Fatal("no reapproval")
			}
			call.Arguments = fmt.Sprintf(`{"id":%q,"interval_seconds":60}`, created.ID)
			interval, needs, err := registry.ApprovalFor(ctx, w, 1, call)
			sqltest.Require(t, err)
			if !needs || update.Digest == interval.Digest {
				t.Fatal("interval not bound")
			}
			call.Name = "watcher.dry_run"
			call.Arguments = fmt.Sprintf(`{"id":%q,"script_path":"watch.sh"}`, created.ID)
			trial, needs, err := registry.ApprovalFor(ctx, w, 1, call)
			sqltest.Require(t, err)
			if !needs || !strings.Contains(trial.Summary, host.file) || trial.Digest == update.Digest {
				t.Fatal("unreviewed trial")
			}
			call.Arguments = fmt.Sprintf(`{"id":%q}`, created.ID)
			for _, op := range []string{"watcher.disable", "watcher.enable", "watcher.dry_run"} {
				call.Name = op
				if _, needs, err := registry.ApprovalFor(ctx, w, 1, call); err != nil || needs {
					t.Fatal(op, err, needs)
				}
				if result := sqltest.InvokeAuthorized(registry, ctx, w, call, p.Action{}); result.Outcome != toolresult.ToolCompleted || host.ran != "echo original" {
					t.Fatal(op, result)
				}
			}
			call.Name = "watcher.run"
			call.Arguments = fmt.Sprintf(`{"id":%q}`, created.ID)
			if result := sqltest.InvokeAuthorized(registry, ctx, w, call, p.Action{}); result.Outcome != toolresult.ToolCompleted || host.ran != "echo original" {
				t.Fatal("snapshot changed", result)
			}
			w.Scheduled = true
			if result := sqltest.InvokeAuthorized(registry, ctx, w, call, p.Action{}); result.Outcome == toolresult.ToolCompleted {
				t.Fatal("background execution")
			}
		})
	}
}
