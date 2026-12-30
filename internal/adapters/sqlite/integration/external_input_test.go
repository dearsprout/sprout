package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	files "github.com/dearsprout/sprout/internal/adapters/exec/files"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	"github.com/dearsprout/sprout/internal/features/apps/builder"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	"github.com/dearsprout/sprout/internal/features/delegation"
	multiagent "github.com/dearsprout/sprout/internal/features/delegation/coordinator"
	agentrole "github.com/dearsprout/sprout/internal/features/roles"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	ext "github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type inputListener struct{ host ext.ToolHost }

func (l *inputListener) Open(_ context.Context, h ext.ToolHost) (ext.ToolListener, error) {
	l.host = h
	return l, nil
}
func (*inputListener) Endpoint() ext.Endpoint { return ext.Endpoint{} }
func (*inputListener) Close() error           { return nil }

type inputDriver struct {
	ext.Thread
	wg     sync.WaitGroup
	prompt func(context.Context, ext.Input, chan<- ext.Event)
}

func (d *inputDriver) Open(context.Context, ext.ThreadSpec) (ext.Thread, error) { return d, nil }
func (*inputDriver) ID() string                                                 { return "fixture" }
func (*inputDriver) Steer(context.Context, ext.Input) error                     { return ext.ErrSteerUnsupported }
func (*inputDriver) Cancel(context.Context) error                               { return nil }
func (d *inputDriver) Close() error                                             { d.wg.Wait(); return nil }
func (d *inputDriver) Prompt(ctx context.Context, in ext.Input) (<-chan ext.Event, error) {
	ch := make(chan ext.Event, 1)
	d.wg.Go(func() { defer close(ch); d.prompt(ctx, in, ch) })
	return ch, nil
}

func inputTurn(t *testing.T, s *sqlite.Store, session, text string) workdata.Work {
	t.Helper()
	ctx := t.Context()
	w := submitDelegationFixture(t, s, ctx, workdata.Submission{SessionID: session, Text: text})
	return sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
}

func TestExternalBuildInputBeforePlanAndExit(t *testing.T) {
	for _, mode := range []string{"live", "restart"} {
		t.Run(mode, func(t *testing.T) { testBuildInput(t, mode == "restart") })
	}
}

func testBuildInput(t *testing.T, restart bool) {
	s, ctx := sqltest.Database(t)
	main, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	brief := appsdata.Brief{Kind: "static", Title: "行程", Request: "做行程表"}
	parent := inputTurn(t, s, main.ID, brief.Request)
	id := record.NewID()
	_, err = s.SubmitAppBuild(ctx, parent, id, brief, delegation.Policy{}.Prepare)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Finish(ctx, parent, "已开始", ""))
	child := sqltest.ClaimDelegationFixture(t, s, ctx, id)
	next := inputTurn(t, s, main.ID, "补充要求")
	fs, err := files.Open(t.TempDir(), t.TempDir(), nil)
	sqltest.Require(t, err)
	defer fs.Close()
	const plan = `{"icon":"books","data_plan":{"records":"无","queries":"无","actions":"无","source":"简报"},"design_brief":{"scene":"行程","identity":"日历","palette":"蓝","typography":"等宽","hero":"日期","layout":"单栏","motion":"无"}}`
	const exit = `{"status":"needs_user_input","summary":"确认出发日","verification_notes":"已保存计划","question":"哪天出发？","options":["周六","周日"]}`
	listener, driver := &inputListener{}, &inputDriver{}
	turn := 0
	driver.prompt = func(ctx context.Context, in ext.Input, ch chan<- ext.Event) {
		turn++
		send := func(text string) {
			if _, err := (multiagent.Coordinator{Store: s, Policy: delegation.Policy{}}).Send(ctx, next, id, record.NewID(), text); err != nil {
				t.Error(err)
			}
		}
		call := func(name, args string, skipped bool) {
			got, err := listener.host.Call(ctx, "app_builder."+name, json.RawMessage(args))
			if err != nil || got.IsError != skipped || skipped && !strings.Contains(got.Text, "input") {
				t.Errorf("%s: %+v %v", name, got, err)
			}
		}
		var updates []string
		for _, m := range in.Messages {
			if m.Role == "user" && strings.Contains(m.Text(), "updated_brief") {
				updates = append(updates, m.Text())
			}
		}
		switch turn {
		case 1:
			send("周末出发")
			send("先到车站")
			oldPlan := strings.Replace(plan, "单栏", "旧版", 1)
			if restart {
				_, _ = listener.host.Call(ctx, "app_builder.finalize_plan", json.RawMessage(oldPlan))
				return
			}
			call("finalize_plan", oldPlan, true)
		case 2:
			if restart && (len(in.Messages) == 0 || in.Messages[0].Role != "tool" || !strings.Contains(in.Messages[0].Text(), "input")) {
				t.Error("missing restored tool receipt")
			}
			if len(updates) != 1 || !strings.Contains(updates[0], "周末出发") || !strings.Contains(updates[0], "先到车站") {
				t.Errorf("wrong update: %v", updates)
			}
			call("finalize_plan", plan, false)
			send("再去公园")
			call("exit", exit, true)
		case 3:
			if len(updates) != 1 || !strings.Contains(updates[0], "再去公园") {
				t.Errorf("wrong final brief: %v", updates)
			}
			call("exit", exit, false)
		default:
			t.Error("extra inference")
			return
		}
		ch <- ext.Event{Kind: ext.TurnDone}
	}
	run := func(interrupt bool) (agent.RunResult, error) {
		r := assistantdata.Role{
			Work: child, Store: s, Log: s, Allowed: func(context.Context, tool.Call) bool { return true },
			Input: agent.RunInput{RunID: id, Lease: job.Lease{JobID: id, Owner: child.Owner, Generation: child.Generation}},
			Agent: agent.Agent{ID: workdata.DelegationAppBuilder, Model: agent.Model{Runtime: "codex", Ref: "fixture"}, Tools: []string{"*"}},
		}
		agentrole.Bind(&r, nil)
		svc := builder.Service{Files: fs, Assets: fstest.MapFS{"templates/static-base/index.html": {Data: []byte("page")}}}
		sqltest.Require(t, svc.Blueprint(ctx, &r))
		if interrupt {
			r.Agent.Hooks = append(r.Agent.Hooks, hook.Hook{Event: hook.PreToolUse, Handler: func(context.Context, hook.Payload) (hook.Decision, error) {
				return hook.Decision{}, job.ErrLease
			}})
		}
		engine := ext.NewRunner(ext.Deps{Name: "codex", Server: listener, Driver: driver, Log: s, Tools: tool.NewExecutor(tool.NewRegistry(), sqlite.Receipts{Store: s})})
		return engine.Run(ctx, &r.Agent, r.Input, nil)
	}
	if restart {
		if _, err := run(true); !errors.Is(err, job.ErrLease) {
			t.Fatalf("expected interruption: %v", err)
		}
		s.Close()
		s, err = sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
		sqltest.Require(t, err)
		defer s.Close()
		sqltest.ExpireDelegationLease(t, s, ctx, id)
		child = sqltest.ClaimDelegationFixture(t, s, ctx, id)
		cp := child.Resume.Cursor
		if len(cp.Pending) != 1 || cp.Pending[0].Name != "app_builder.finalize_plan" || cp.InFlight != nil || cp.Offsets["1"] != 0 {
			t.Fatal("wrong recovery point")
		}
	}
	result, err := run(false)
	sqltest.Require(t, err)
	cp, items, _, err := s.Load(ctx, id)
	sqltest.Require(t, err)
	b, err := s.LoadAppBuild(ctx, child)
	sqltest.Require(t, err)
	var receipts, skipped, updates int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT COUNT(*) FROM run_call_receipts WHERE run_id=? AND result_json IS NOT NULL", id).Scan(&receipts))
	for _, it := range items {
		if it.ToolOutcome == toolresult.ToolNotDispatched {
			skipped++
		}
		if it.Role == "user" && strings.Contains(it.Text(), "updated_brief") {
			updates++
		}
	}
	if result.Status != "completed" || turn != 3 || receipts != 1 || skipped != 2 || updates != 2 || !cp.Completed || cp.InFlight != nil || len(cp.Pending) != 0 ||
		cp.Offsets["1"] != b.InputSeq || b.InputSeq < 3 || b.Plan == nil || b.Plan.Design["layout"] != "单栏" || b.Question == nil ||
		b.Brief.Request != brief.Request+"\n周末出发\n先到车站\n再去公园" {
		t.Fatalf("status=%s turns=%d receipts=%d skipped=%d updates=%d offsets=%v build=%+v", result.Status, turn, receipts, skipped, updates, cp.Offsets, b)
	}
}

// Register a synthetic background result through the real store. Exercise
// both the dispatch transaction and the final ParkProcesses/Finish checks.
func TestExternalMailboxFences(t *testing.T) {
	for _, kind := range []string{"chat", "subagent"} {
		t.Run(kind, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			main, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			parent := inputTurn(t, s, main.ID, "start")
			w := parent
			if kind == "subagent" {
				child, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{ID: record.NewID(), SessionID: main.ID, ParentID: parent.ID, Kind: kind, Text: "child"})
				sqltest.Require(t, err)
				w = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
			}
			listener, driver := &inputListener{}, &inputDriver{}
			reg := tool.NewRegistry()
			var owner hostport.Owner
			sqltest.Require(t, reg.Register(tool.Definition{Tool: tool.Specification("process.exec", nil), Version: "one", Handler: func(ctx context.Context, a tool.Action) (tool.Result, error) {
				var err error
				owner, err = s.RegisterProcess(ctx, w, a.Call)
				return tool.Result{Text: "registered"}, err
			}}))
			reading, release := make(chan struct{}), make(chan struct{})
			sqltest.Require(t, reg.Register(tool.Definition{Tool: tool.Specification("read", nil), Version: "one", Annotations: tool.Annotations{ReadOnly: true}, Handler: func(ctx context.Context, a tool.Action) (tool.Result, error) {
				close(reading)
				select {
				case <-release:
					return tool.Result{Text: "original read"}, nil
				case <-ctx.Done():
					return tool.Result{}, ctx.Err()
				}
			}}))
			sqltest.Require(t, reg.Register(tool.Definition{Tool: tool.Specification("other", nil), Version: "one", Annotations: tool.Annotations{ReadOnly: true}, Handler: func(context.Context, tool.Action) (tool.Result, error) {
				t.Error("old action executed")
				return tool.Result{}, nil
			}}))
			r := assistantdata.Role{
				Work: w, Store: s, Log: s,
				Input: agent.RunInput{RunID: w.ID, Lease: job.Lease{JobID: w.ID, Owner: w.Owner, Generation: w.Generation}, Input: []agent.Item{agent.Text("user", w.Text)}},
				Agent: agent.Agent{ID: kind, Model: agent.Model{Runtime: "codex", Ref: "fixture"}, Registry: reg, Tools: []string{"*"}, Budget: agent.Budget{MaxAttempts: 4, MaxToolCalls: 3},
					Authorize: []tool.Authorizer{func(context.Context, tool.Action) (hook.Decision, error) {
						return hook.Decision{Verdict: hook.Allow}, nil
					}}},
			}
			agentrole.Bind(&r, nil)
			r.OnStop(func(ctx context.Context, p hook.Payload) (hook.Decision, error) {
				if p.Text == "before stop" {
					_, err := s.SubmitWorkInput(ctx, main.ID, w.ID, record.NewID(), "late input")
					return hook.Decision{}, err
				}
				return hook.Decision{}, nil
			})
			r.Mailboxes()
			r.OnStop(func(ctx context.Context, p hook.Payload) (hook.Decision, error) {
				return hook.Decision{}, s.Finish(ctx, w, p.Text, "")
			})
			turn := 0
			driver.prompt = func(ctx context.Context, in ext.Input, ch chan<- ext.Event) {
				turn++
				text := "done"
				switch turn {
				case 1:
					got, err := listener.host.Call(ctx, "process.exec", json.RawMessage(`{"command":"fixture"}`))
					if err != nil || got.Text != "registered" {
						t.Errorf("register: %v %v", got, err)
						return
					}
					read := make(chan ext.ToolResult, 1)
					go func() {
						v, _ := listener.host.Call(ctx, "read", json.RawMessage(`{}`))
						read <- v
					}()
					select {
					case <-reading:
					case <-ctx.Done():
						return
					}
					c := hostport.Completion{Owner: owner, Result: execcontract.Result{SessionID: hostport.ProcessID(owner), Status: "completed", Stdout: "background marker"}}
					if err := s.ReceiveProcessCompletion(ctx, c); err != nil {
						t.Error(err)
						return
					}
					got, err = listener.host.Call(ctx, "other", json.RawMessage(`{}`))
					close(release)
					if v := <-read; v.IsError || v.Text != "original read" {
						t.Errorf("lost in-flight read: %v", v)
					}
					if err != nil || !got.IsError || !strings.Contains(got.Text, "input") {
						t.Errorf("dispatch: %v %v", got, err)
					}
					text = "stale"
				case 2:
					if len(in.Messages) != 1 || !strings.Contains(in.Messages[0].Text(), "background marker") {
						t.Errorf("wrong background input: %+v", in)
					}
					text = "before stop"
				case 3:
					if len(in.Messages) != 1 || in.Messages[0].Text() != "late input" {
						t.Errorf("wrong last input: %+v", in)
					}
				default:
					t.Error("extra turn")
					return
				}
				ch <- ext.Event{Kind: ext.MessageDone, Text: text}
				ch <- ext.Event{Kind: ext.TurnDone}
			}
			engine := ext.NewRunner(ext.Deps{Name: "codex", Server: listener, Driver: driver, Log: s, Tools: tool.NewExecutor(reg, sqlite.Receipts{Store: s})})
			out, err := engine.Run(ctx, &r.Agent, r.Input, nil)
			sqltest.Require(t, err)
			cp, _, _, err := s.Load(ctx, w.ID)
			sqltest.Require(t, err)
			final, err := s.WorkByID(ctx, main.ID, w.ID)
			sqltest.Require(t, err)
			if turn != 3 || out.Status != "completed" || final.State != "completed" || final.Result != "done" || final.Failures != 0 || cp.Offsets["1"] == 0 || cp.Offsets["2"] == 0 || cp.ToolCalls != 2 {
				t.Fatalf("turns=%d result=%s state=%s offsets=%v calls=%d", turn, final.Result, final.State, cp.Offsets, cp.ToolCalls)
			}
		})
	}
}
