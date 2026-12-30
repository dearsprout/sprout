package bootstrap_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/roles"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/builtin"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestRunTraces(t *testing.T) {
	data, err := os.ReadFile("../runtime/engine/builtin/testdata/traces.json")
	sqltest.Require(t, err)
	var cases []struct {
		Name, Input, Wait string
		Steps             []string
		Calls             int
	}
	sqltest.Require(t, json.Unmarshal(data, &cases))
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			sess, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "traces"})
			sqltest.Require(t, err)
			_, err = s.Submit(ctx, workdata.Submission{SessionID: sess.ID, Text: tc.Input})
			sqltest.Require(t, err)
			w, err := s.Claim(ctx, "runner", time.Minute)
			sqltest.Require(t, err)
			in := agent.RunInput{RunID: w.ID, Lease: job.Lease{JobID: w.ID, Owner: w.Owner, Generation: w.Generation}, Input: []agent.Item{agent.Text("user", tc.Input)}}
			if tc.Name == "expired" {
				_, err = s.Pool.Exec("UPDATE work_executions SET lease_expires_at=NULL WHERE work_id=?", w.ID)
				sqltest.Require(t, err)
			}
			if tc.Name == "private" {
				v := agent.Text("model", "portable")
				v.Message.Parts = append(v.Message.Parts, llm.Part{Type: "reasoning", Signature: "secret", Provider: &llm.ProviderMeta{Provider: "p", Model: "b"}})
				in.History = []agent.Item{v}
			}
			p := &llmtest.Script{}
			for step, part := range tc.Steps {
				m := llm.Message{Role: "assistant"}
				if part == "done" {
					m = agent.Text("model", "done").Message
				} else {
					for j, name := range strings.Split(part, ",") {
						m.Parts = append(m.Parts, llm.Part{Type: "tool_call", ToolCall: &llm.ToolCall{ID: fmt.Sprintf("%d-%d", step, j), Name: name, Arguments: "{}"}})
					}
				}
				p.Replies = append(p.Replies, llmtest.Reply{Response: llm.Response{Message: m}})
			}
			client, err := llm.NewClient(map[string]llm.ProviderRegistration{"p": {Models: []llm.ModelSpec{{Name: "a", ContextWindow: 1000}}, Provider: p}})
			sqltest.Require(t, err)
			reg := tool.NewRegistry()
			var calls atomic.Int32
			both := make(chan struct{})
			crash := errors.New("interrupted")
			for _, name := range []string{"lookup", "file.write", "spawn"} {
				sqltest.Require(t, reg.Register(tool.Definition{Tool: llm.Tool{Name: name, Parameters: json.RawMessage(`{"type":"object"}`)}, Version: "1", Annotations: tool.Annotations{ReadOnly: name == "lookup"}, Handler: func(ctx context.Context, a tool.Action) (tool.Result, error) {
					n := calls.Add(1)
					if tc.Name == "parallel" {
						if n == 2 {
							close(both)
						}
						select {
						case <-both:
						case <-time.After(time.Second):
							return tool.Result{}, errors.New("serialized reads")
						}
					}
					if (tc.Name == "crash" || tc.Name == "retry") && n == 1 {
						return tool.Result{}, crash
					}
					if name == "spawn" {
						return tool.Result{WaitKind: "subagent", Ref: "c"}, nil
					}
					return tool.Result{Text: strings.Repeat("x", 1500)}, nil
				}}))
			}
			approved := false
			a := agent.Agent{ID: "main", Model: agent.Model{Ref: "p/a"}, Tools: regNames(), Budget: agent.Budget{MaxSteps: 4, MaxToolCalls: 4}, Authorize: []tool.Authorizer{func(context.Context, tool.Action) (hook.Decision, error) {
				if tc.Wait == "approval" && !approved {
					return hook.Decision{Verdict: hook.Wait, Ref: "a"}, nil
				}
				return hook.Decision{Verdict: hook.Allow}, nil
			}}}
			if tc.Name == "compact" {
				a.Context.CompactAt = .3
				a.Compact = []agent.Compactor{builtin.ClearOldToolResults(0)}
			}
			if tc.Name == "cache" {
				a.Dynamic = []prompt.Dynamic{func(context.Context, prompt.RenderInput) (string, error) { return "now", nil }}
			}
			inbox := sqlite.RunInbox{Store: s}
			runner := builtin.NewRunner(builtin.Deps{LLM: client, Tools: tool.NewExecutor(reg, sqlite.Receipts{Store: s}), Log: s, Inbox: inbox})
			run := roles.Entry(runner)
			res, err := run(ctx, &a, in, nil)
			if tc.Name == "expired" {
				if !errors.Is(err, job.ErrLease) || len(p.Requests) != 0 {
					t.Fatal(err)
				}
				return
			}
			if tc.Name == "crash" || tc.Name == "retry" {
				if !errors.Is(err, crash) {
					t.Fatal(err)
				}
				res, err = run(ctx, &a, in, nil)
				if tc.Name == "crash" {
					if !errors.Is(err, tool.ErrUncertain) || calls.Load() != 1 {
						t.Fatal(err, calls.Load())
					}
					return
				}
			}
			sqltest.Require(t, err)
			if tc.Wait != "" {
				if res.Status != "waiting" || res.Wait.Kind != tc.Wait {
					t.Fatal(res)
				}
				approved = true
				if tc.Wait == "subagent" {
					sqltest.Require(t, inbox.Append(ctx, w.ID, agent.Text("external", "result")))
				}
				res, err = run(ctx, &a, in, nil)
				sqltest.Require(t, err)
			}
			if res.Status != "completed" || int(calls.Load()) != tc.Calls || len(p.Requests) != len(tc.Steps) {
				t.Fatal(res, calls.Load())
			}
			cp, items, ok, err := s.Load(ctx, w.ID)
			sqltest.Require(t, err)
			if !ok || !cp.Completed || int64(len(items)) != cp.ItemSeq {
				t.Fatal(cp)
			}
			if tc.Name == "compact" && len(agent.View(items)) != 4 {
				t.Fatal("missing replacement")
			}
			if tc.Name == "private" && len(p.Requests[0].Messages[0].Parts) != 1 {
				t.Fatal("private data escaped")
			}
			if tc.Name == "child" && cp.InboxSeq != 1 {
				t.Fatal(cp)
			}
			if tc.Name == "cache" {
				for _, q := range p.Requests {
					if q.CacheBreakpoints[0] != len(q.Messages)-2 {
						t.Fatal(q.CacheBreakpoints)
					}
				}
			}
			var seq int64
			sqltest.Require(t, runner.Replay(ctx, w.ID, 1, func(e agent.Event) error {
				if e.Seq <= seq || e.Seq <= 1 {
					t.Fatal(e)
				}
				seq = e.Seq
				return nil
			}))
			if seq != cp.ItemSeq {
				t.Fatal(seq)
			}
			sqltest.Require(t, s.Finish(ctx, w, "done", ""))
			final, err := s.WorkByID(ctx, sess.ID, w.ID)
			sqltest.Require(t, err)
			if final.State != "completed" {
				t.Fatal(final.State)
			}
		})
	}
}

func regNames() []string { return []string{"lookup", "file.write", "spawn"} }
