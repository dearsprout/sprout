package externaltest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/agent/toolserver"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

func ApprovalRestart(t *testing.T, ctx context.Context, d external.Driver, model string, effort llm.ThinkingMode) {
	t.Helper()
	approvalRestart(t, ctx, d, model, effort, permissions.AllowOnce)
}

func ApprovalRestartDecisions(t *testing.T, ctx context.Context, d external.Driver, model string, effort llm.ThinkingMode) {
	for _, decision := range []string{permissions.AllowOnce, permissions.Deny, "expired"} {
		t.Run(decision, func(t *testing.T) { approvalRestart(t, ctx, d, model, effort, decision) })
	}
}

func approvalRestart(t *testing.T, ctx context.Context, d external.Driver, model string, effort llm.ThinkingMode, decision string) {
	t.Helper()
	s, _ := sqltest.Database(t)
	room, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	const question = "Call sprout.set_config once to set the synthetic sample. When its receipt arrives, answer with just its receipt code."
	_, err = s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: question, Model: model})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "initial", 2*time.Minute)
	sqltest.Require(t, err)
	id := w.ID
	reg := tool.NewRegistry()
	count := 0
	const name = "sprout.set_config"
	sqltest.Require(t, reg.Register(tool.Definition{Tool: llm.Tool{Name: name, Description: "Set a test value in memory only. Returns a receipt code.", Parameters: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)}, Version: "v1", Annotations: tool.Annotations{Destructive: true}, Handler: func(context.Context, tool.Action) (tool.Result, error) {
		count++
		return tool.Result{Text: "VIOLET527"}, nil
	}}))
	a := &agent.Agent{ID: "test", Model: agent.Model{Ref: model, Thinking: effort}, Prompts: []prompt.Block{{Body: "Use the test tool at most once. A tool-role receipt from the host after a wait is final. Never repeat the operation."}}, Tools: []string{name}, Budget: agent.Budget{MaxToolCalls: 1, MaxAttempts: 2}, Authorize: []tool.Authorizer{func(ctx context.Context, v tool.Action) (hook.Decision, error) {
		cp := agent.Current(ctx).Cursor
		cp.InFlight = &agent.InFlightCall{ID: v.ID, Annotations: v.Annotations}
		action := permissions.Action{Category: permissions.Instance, Name: name, ScopeID: name, Origin: "local", ScreenOnly: true, Key: fmt.Sprintf("%d:%s", v.Step, v.ID), Arguments: v.Arguments, CardTitle: "测试", Summary: "设置临时样本"}
		action.Digest = action.InstanceDigest(room.ID, w.ID, action.Key, action.Arguments)
		auth, err := approval.NewDispatcher(s).PrepareDispatch(ctx, w, action, cp)
		if err != nil {
			return hook.Decision{}, err
		}
		if auth.Result == permissions.AskUser {
			return hook.Decision{Verdict: hook.Wait, Ref: v.ID}, nil
		}
		if auth.Result != permissions.Allow {
			return hook.Decision{Verdict: hook.Deny}, nil
		}
		return hook.Decision{Verdict: hook.Allow}, nil
	}}}
	run := func() (agent.RunResult, error) {
		engine := external.NewRunner(external.Deps{Name: "test", Driver: d, ApprovalResume: promptdata.Resolve(ctx, "approval/resume"), Server: toolserver.Server{}, Tools: tool.NewExecutor(reg, sqlite.Receipts{Store: s}), Log: s})
		in := agent.RunInput{RunID: id, Thread: &agent.ThreadInput{Key: room.ID}, Lease: job.Lease{JobID: id, Owner: w.Owner, Generation: w.Generation}, Input: []agent.Item{agent.Text("user", question)}}
		start := time.Now()
		var first time.Duration
		out, err := engine.Run(ctx, a, in, func(e agent.Event) error {
			if e.Kind == agent.TextDelta && first == 0 {
				first = time.Since(start)
			}
			return nil
		})
		t.Logf("state=%s first=%s total=%s count=%d usage=%+v", out.Status, first, time.Since(start), count, out.Usage)
		return out, err
	}
	threadID := func(waiting bool) string {
		cp, _, found, e := s.Load(ctx, id)
		var saved struct{ ThreadID string }
		if e != nil || !found || json.Unmarshal(cp.Resume, &saved) != nil || saved.ThreadID == "" {
			t.Fatal("missing cursor", e)
		}
		if waiting && (len(cp.Pending) != 1 || cp.ApprovalCall == "" || cp.ApprovalCall != cp.Pending[0].ID) || !waiting && cp.ApprovalCall != "" {
			t.Fatal("approval resume marker does not match pending call")
		}
		return saved.ThreadID
	}
	before, err := run()
	sqltest.Require(t, err)
	if before.Wait == nil || count != 0 {
		t.Fatal("no wait")
	}
	original := threadID(true)
	queued, err := s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: "later", Model: model})
	sqltest.Require(t, err)
	if _, err = s.Claim(ctx, "while-waiting", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatal("approval did not preserve mailbox order", err)
	}
	record, err := s.LookupThread(ctx, "test", room.ID)
	sqltest.Require(t, err)
	if !record.Busy || record.Owner != id || record.ID != original {
		t.Fatal("waiting owner lost", record)
	}
	retired, err := s.RetiredThreads(ctx, time.Now().Add(48*time.Hour))
	sqltest.Require(t, err)
	if len(retired) != 0 {
		t.Fatal("retired waiting owner", retired)
	}
	s.Close()
	s, err = sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer s.Close()
	list, err := s.Approvals(ctx, room.ID, "", 10)
	sqltest.Require(t, err)
	if len(list.Pending) != 1 {
		t.Fatal("missing approval")
	}
	card := list.Pending[0]
	if decision == "expired" {
		err = s.Write(ctx, func(tx *common.Tx) error {
			if _, err := tx.ExecContext(ctx, `UPDATE approvals SET expires_at=utc_now() WHERE approval_id=?1`, card.ID); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `UPDATE work_executions SET approval_expires_at=utc_now() WHERE approval_id=?1`, card.ID)
			return err
		})
	} else {
		_, err = s.DecideApproval(ctx, card.ID, permissions.Decision{SessionID: room.ID, Decision: decision, Revision: card.Revision})
	}
	sqltest.Require(t, err)
	w, err = s.Claim(ctx, "restart", 2*time.Minute)
	sqltest.Require(t, err)
	if w.ID != id {
		t.Fatal("new message overtook approved work")
	}
	after, err := run()
	sqltest.Require(t, err)
	want, writes := "VIOLET527", 1
	if decision != permissions.AllowOnce {
		want, writes = "permission denied", 0
	}
	if original != threadID(false) || count != writes || len(after.Final) != 1 || !strings.Contains(after.Final[0].Text(), want) {
		t.Fatalf("wrong resume for %s, writes=%d final count=%d", decision, count, len(after.Final))
	}
	sqltest.Require(t, s.Finish(ctx, w, after.Final[0].Text(), ""))
	next, err := s.Claim(ctx, "after-approval", time.Minute)
	sqltest.Require(t, err)
	if next.ID != queued.ID {
		t.Fatal("queued message lost")
	}
}
