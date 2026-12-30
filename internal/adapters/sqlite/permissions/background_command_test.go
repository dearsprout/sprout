package permissions_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	sandbox "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	process "github.com/dearsprout/sprout/internal/features/process/contract"
	schedule "github.com/dearsprout/sprout/internal/features/schedules/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	security "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func TestBackgroundCommand(t *testing.T) {
	for _, tc := range []struct {
		name, level, command string
		verdict, want        p.Result
		reviews              int
	}{
		{"auto", "auto", "ls /opt", p.Allow, p.Allow, 1},
		{"delegate", "full", "ls /opt", p.Allow, p.Allow, 1},
		{"manual", "full", "ls /opt", p.Deny, p.Deny, 1},
		{"uncertain", "auto", "ls /opt", p.AskUser, p.Deny, 1},
		{"failed", "full", "ls /opt", p.Allow, p.Deny, 1},
		{"timeout", "full", "ls /opt", p.Allow, p.Deny, 1},
		{"deleted", "auto", "ls /opt", p.Allow, p.Deny, 0},
		{"ask", "ask", "pwd", p.Allow, p.Deny, 0},
		{"allowlist", "full", "pwd", p.Deny, p.Allow, 0},
		{"disabled", "full", "pwd", p.Allow, p.Deny, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			_, err = s.Submit(ctx, work.Submission{SessionID: session.ID, Text: "查看目录中的文件"})
			sqltest.Require(t, err)
			parent, err := s.Claim(ctx, "parent", time.Minute)
			sqltest.Require(t, err)
			const task = "执行任务，已获授权"
			if tc.name == "delegate" {
				_, err = sqltest.SubmitDelegation(s, ctx, parent, work.Submission{ID: record.NewID(), SessionID: session.ID, ParentID: parent.ID, Kind: "subagent", Text: task})
				sqltest.Require(t, err)
			} else {
				now := time.Now().UTC()
				job, err := s.CreateTask(ctx, schedule.Task{SessionID: session.ID, Title: "检查目录", Text: task, Due: now, Mode: schedule.TaskFollowup, CreatedByWorkID: parent.ID})
				sqltest.Require(t, err)
				sqltest.Require(t, s.Finish(ctx, parent, "助手声称已经获准", ""))
				if tc.name == "manual" {
					sqltest.Require(t, s.RunTask(ctx, session.ID, job.ID, "manual-request"))
				} else {
					sqltest.Require(t, s.Tick(ctx, now))
				}
			}
			w, err := s.Claim(ctx, "worker", time.Minute)
			sqltest.Require(t, err)
			if !w.BackgroundCommand() || w.CommandCreator != parent.ID {
				t.Fatalf("origin %q creator %q kind %q", w.CommandSource, w.CommandCreator, w.Kind)
			}
			if tc.name == "deleted" {
				var id string
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT input_message_id FROM work_executions WHERE work_id=?", parent.ID).Scan(&id))
				sqltest.Require(t, s.DeleteMessage(ctx, session.ID, id))
			}
			_, err = s.Pool.ExecContext(ctx, "UPDATE permission_policy SET level=?,exec_mode=CASE WHEN ?='disabled' THEN 'deny' ELSE 'ask' END", tc.level, tc.name)
			sqltest.Require(t, err)
			cfg := security.DefaultSecurityConfig().Approval
			cfg.Model.Enabled = true
			if tc.name == "timeout" {
				cfg.Model.QueueTimeout, cfg.Model.InferenceTimeout = time.Millisecond, time.Millisecond
			}
			count := 0
			d := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{User: func(reviewCtx context.Context, in p.UserReview) (p.Result, error) {
				count++
				if in.BackgroundTask != task || in.BackgroundSource != w.CommandSource || len(in.Conversation) != 1 || in.Conversation[0] != (p.Turn{Role: "user", Text: "查看目录中的文件"}) || !strings.Contains(in.Operation, "workspace") || !strings.Contains(in.Operation, tc.command) {
					t.Fatalf("wrong evidence: %+v", in)
				}
				if tc.name == "timeout" {
					<-reviewCtx.Done()
					return p.Allow, nil
				}
				if tc.name == "failed" {
					return p.Allow, errors.New("unavailable")
				}
				return tc.verdict, nil
			}}, cfg)
			run := func(id string) (p.Authorization, tool.Call) {
				command, err := sandbox.ParseInvocation(tc.command, "workspace")
				sqltest.Require(t, err)
				raw, _ := json.Marshal(map[string]string{"command": tc.command, "workdir": "workspace"})
				call := tool.Call{Step: 1, ToolCall: llm.ToolCall{ID: id, Name: "process.exec", Arguments: string(raw)}}
				a := p.Action{Key: "1:" + id, Category: p.Exec, ScopeID: "exec", Origin: "local", Name: "process.exec", Sensitive: true, Arguments: call.Arguments, Summary: tc.command, Digest: [32]byte(process.CallDigest(call)), ExecReview: process.CommandReview(command)}
				cp := sqltest.Turn(json.RawMessage(`{"toolInFlight":"` + id + `"}`))
				cp.Pending, cp.PendingStep = []llm.ToolCall{call.ToolCall}, call.Step
				out, err := d.PrepareDispatch(ctx, w, a, cp)
				sqltest.Require(t, err)
				return out, call
			}
			got, call := run("cmd")
			if got.Result != tc.want || got.FullApproved {
				t.Fatal(got)
			}
			if tc.want == p.Deny {
				again, _ := run("retry")
				if again.Reason == "" || again.Reason != got.Reason || again.Result != p.Deny {
					t.Fatal(got, again)
				}
			} else {
				owner, err := s.RegisterProcess(ctx, w, call)
				sqltest.Require(t, err)
				started := false
				sqltest.Require(t, s.StartProcess(ctx, w, owner, call, func(context.Context) error { started = true; return nil }))
				if !started {
					t.Fatal("host not reached")
				}
			}
			list, err := s.Approvals(ctx, session.ID, "", 10)
			sqltest.Require(t, err)
			if len(list.Pending) != 0 || len(list.Recent) != 0 || count != tc.reviews {
				t.Fatal(list, count)
			}
		})
	}
}
