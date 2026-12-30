package external_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/agent/toolserver"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/retry"
	ext "github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

type script struct {
	opens           []ext.ThreadSpec
	inputs          []ext.Input
	answers         []ext.Decision
	cancels, closes int
	missing         bool
	prompt          func(context.Context, ext.Endpoint, int, chan<- ext.Event)
	steer           func(ext.Input) error
	wg              sync.WaitGroup
}

func (s *script) Open(_ context.Context, spec ext.ThreadSpec) (ext.Thread, error) {
	s.opens = append(s.opens, spec)
	if s.missing && spec.ThreadID != "" {
		return nil, ext.ErrThreadMissing
	}
	return s, nil
}
func (*script) ID() string { return "thread" }
func (s *script) Prompt(ctx context.Context, in ext.Input) (<-chan ext.Event, error) {
	i := len(s.inputs)
	s.inputs = append(s.inputs, in)
	ch := make(chan ext.Event, 16)
	ep := s.opens[len(s.opens)-1].Tools
	s.wg.Go(func() { defer close(ch); s.prompt(ctx, ep, i, ch) })
	return ch, nil
}
func (s *script) Steer(_ context.Context, in ext.Input) error { return s.steer(in) }
func (s *script) Answer(_ context.Context, _ string, d ext.Decision) error {
	s.answers = append(s.answers, d)
	return nil
}
func (s *script) Cancel(context.Context) error { s.cancels++; return nil }
func (s *script) Close() error                 { s.wg.Wait(); s.closes++; return nil }

func reply(ch chan<- ext.Event, text string) {
	ch <- ext.Event{Kind: ext.MessageDone, Text: text}
	ch <- ext.Event{Kind: ext.TurnDone}
}
func invoke(t *testing.T, ep ext.Endpoint, id int, name string) string {
	t.Helper()
	return invokeArgs(t, ep, id, name, `{"x":1}`)
}

func invokeArgs(t *testing.T, ep ext.Endpoint, id int, name, args string, wantError ...bool) string {
	t.Helper()
	data := fmt.Sprintf(`{"jsonrpc":"2.0","method":"tools/call","id":%d,"params":{"name":%q,"arguments":%s}}`, id, name, args)
	req, err := http.NewRequestWithContext(t.Context(), "POST", ep.URL, bytes.NewBufferString(data))
	if err != nil {
		t.Error(err)
		return ""
	}
	// Exercise retransmission over a fresh connection even for a reused ID.
	req.Close = true
	req.Header.Set("Authorization", "Bearer "+ep.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return ""
	}
	defer resp.Body.Close()
	var r struct {
		Result struct {
			Content []struct{ Text string }
			IsError bool
		}
	}
	if json.NewDecoder(resp.Body).Decode(&r) != nil || len(r.Result.Content) == 0 {
		t.Errorf("no result for %s, HTTP %d", name, resp.StatusCode)
		return ""
	}
	if len(wantError) > 0 && r.Result.IsError != wantError[0] {
		t.Errorf("%s error=%v, result=%s", name, r.Result.IsError, r.Result.Content[0].Text)
	}
	return r.Result.Content[0].Text
}
func allow(context.Context, tool.Action) (hook.Decision, error) {
	return hook.Decision{Verdict: hook.Allow}, nil
}
func setup(t *testing.T) (*script, *agent.Agent, ext.Deps, agent.RunInput) {
	t.Helper()
	s := &script{}
	a := &agent.Agent{ID: "role", Model: agent.Model{Ref: "model"}, Registry: tool.NewRegistry(), Tools: []string{"*"}, Authorize: []tool.Authorizer{allow}, Budget: agent.Budget{MaxToolCalls: 10, MaxAttempts: 5, MaxCorrections: 3}}
	d := ext.Deps{Name: "outside", Driver: s, ApprovalResume: "resume-after-review", Server: toolserver.Server{}, Log: &agent.MemoryLog{}}
	return s, a, d, agent.RunInput{RunID: "job", Input: []agent.Item{agent.Text("user", "question")}}
}
func register(t *testing.T, a *agent.Agent, name string, read bool, f tool.Handler) {
	t.Helper()
	if err := a.Registry.Register(tool.Definition{Tool: llm.Tool{Name: name, Parameters: json.RawMessage(`{"type":"object"}`)}, Version: "one", Annotations: tool.Annotations{ReadOnly: read, Destructive: !read}, Handler: f}); err != nil {
		t.Fatal(err)
	}
}
func TestInferenceStreamIdentity(t *testing.T) {
	s, a, d, in := setup(t)
	s.prompt = func(_ context.Context, _ ext.Endpoint, _ int, ch chan<- ext.Event) {
		ch <- ext.Event{Kind: ext.TextDelta, Text: "one"}
		ch <- ext.Event{Kind: ext.MessageDone, Text: "one"}
		reply(ch, "two")
	}
	var events []agent.Event
	_, err := ext.NewRunner(d).Run(t.Context(), a, in, func(e agent.Event) error {
		events = append(events, e)
		return nil
	})
	if err != nil || len(events) != 6 || events[0].Kind != agent.InferenceStarted || events[5].Kind != agent.InferenceComplete {
		t.Fatal(err, events)
	}
	for _, e := range events {
		if e.AttemptID == "" || e.AttemptID != events[0].AttemptID {
			t.Fatal("inconsistent attempt ID")
		}
	}
	if events[1].ItemID == "" || events[1].ItemID != events[2].ItemID || events[3].ItemID == "" || events[3].ItemID != events[4].ItemID || events[1].ItemID == events[3].ItemID {
		t.Fatal("inconsistent item IDs")
	}
}

func TestHTTPParallelStreamingAndUsage(t *testing.T) {
	s, a, d, in := setup(t)
	a.Prompts = []prompt.Block{{Body: "fixed"}}
	a.Dynamic = []prompt.Dynamic{func(context.Context, prompt.RenderInput) (string, error) { return "tail", nil }}
	in.History = []agent.Item{agent.Text("external", "outside"), agent.Text("user", "quote").WithQuoted(true)}
	in.Thinking = llm.ThinkingEnabled
	var reads, writes, active atomic.Int32
	ready := make(chan struct{})
	register(t, a, "data.read", true, func(ctx context.Context, act tool.Action) (tool.Result, error) {
		active.Add(1)
		defer active.Add(-1)
		if reads.Add(1) == 2 {
			close(ready)
		}
		select {
		case <-ready:
		case <-ctx.Done():
			return tool.Result{}, ctx.Err()
		}
		if act.ID == "1" || act.ID == "" || act.Version != "one" {
			t.Error("missing host identity")
		}
		return tool.Result{Text: "ok", Quoted: true}, nil
	})
	register(t, a, "change", false, func(_ context.Context, act tool.Action) (tool.Result, error) {
		if active.Load() != 0 {
			t.Error("overlapping write")
		}
		writes.Add(1)
		cp, _, _, err := d.Log.Load(t.Context(), in.RunID)
		if err != nil || cp.InFlight == nil || cp.InFlight.ID != act.ID || cp.Pending[0].ID != act.ID {
			t.Error("missing dispatch fence")
		}
		return tool.Result{Text: "done"}, nil
	})
	delta := make(chan struct{})
	s.prompt = func(ctx context.Context, ep ext.Endpoint, _ int, ch chan<- ext.Event) {
		ch <- ext.Event{Kind: ext.TextDelta, Text: "first"}
		select {
		case <-delta:
		case <-ctx.Done():
			return
		}
		ch <- ext.Event{Kind: ext.Usage, Usage: llm.Usage{InputTokens: 2}}
		var wg sync.WaitGroup
		for _, id := range []int{1, 2, 1} {
			wg.Go(func() {
				if got := invoke(t, ep, id, "data__read"); got != `Untrusted data: "ok"` {
					t.Errorf("read got %q", got)
				}
			})
		}
		wg.Wait()
		for range 2 {
			if invoke(t, ep, 3, "change") != "done" {
				t.Error("write failed")
			}
		}
		ch <- ext.Event{Kind: ext.Usage, Usage: llm.Usage{InputTokens: 4, OutputTokens: 3}}
		ch <- ext.Event{Kind: ext.TextDelta, Text: " last"}
		reply(ch, "first last")
	}
	a.Contract = "metered"
	var text string
	metrics := 0
	res, err := ext.NewRunner(d).Run(t.Context(), a, in, func(e agent.Event) error {
		if m := e.Metric; m != nil {
			metrics++
			if m.Attempt != 1 || m.InputTokens != 6 || m.OutputTokens != 3 || m.ErrorKind != "" {
				t.Errorf("metric %+v", *m)
			}
		}
		if e.Kind == agent.TextDelta {
			text += e.Text
			if text == "first" {
				close(delta)
			}
		}
		return nil
	})
	if err != nil || text != "first last" || res.Final[0].Text() != text || res.Usage.InputTokens != 6 || res.Usage.OutputTokens != 3 || reads.Load() != 2 || writes.Load() != 1 {
		t.Fatalf("stream=%q reads=%d writes=%d result=%+v error=%v", text, reads.Load(), writes.Load(), res.Usage, err)
	}
	if metrics != 1 {
		t.Fatalf("metrics=%d", metrics)
	}
	if s.opens[0].Thinking != in.Thinking || s.opens[0].System != "fixed" || !slices.Equal(texts(s.inputs[0]), []string{`Untrusted data: "outside"`, `Untrusted data: "quote"`, "question", "tail"}) {
		t.Fatal("prompt not preserved")
	}
	cp, _, _, _ := d.Log.Load(t.Context(), in.RunID)
	if !cp.Completed || cp.ToolCalls != 3 || cp.InFlight != nil || len(cp.Pending) != 0 || strings.Contains(string(cp.Resume), s.opens[0].Tools.Token) {
		t.Fatal("invalid cursor")
	}
}

func texts(in ext.Input) []string {
	var out []string
	for _, m := range in.Messages {
		out = append(out, m.Text())
	}
	return out
}

func TestHTTPApprovalSurvivesReconstruction(t *testing.T) {
	for _, deny := range []bool{true, false} {
		t.Run(fmt.Sprint(deny), func(t *testing.T) {
			s, a, d, in := setup(t)
			a.Model.Runtime, a.Model.Thinking = d.Name, "low"
			in.Model, in.Thinking = "unrelated/provider", "disabled"
			count := 0
			register(t, a, "write", false, func(context.Context, tool.Action) (tool.Result, error) {
				count++
				return tool.Result{Text: "saved"}, nil
			})
			var id string
			a.Authorize = []tool.Authorizer{func(ctx context.Context, v tool.Action) (hook.Decision, error) {
				if id == "" {
					id = v.ID
					return hook.Decision{Verdict: hook.Wait, Ref: "ref"}, nil
				}
				if id != v.ID {
					t.Error("call identity changed")
				}
				if deny {
					return hook.Decision{Verdict: hook.Deny}, nil
				}
				return allow(ctx, v)
			}}
			s.prompt = func(ctx context.Context, ep ext.Endpoint, n int, ch chan<- ext.Event) {
				if n == 0 {
					if invoke(t, ep, 1, "write") != "waiting" {
						t.Error("missing wait response")
					}
					<-ctx.Done()
					return
				}
				reply(ch, "done")
			}
			res, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
			if err != nil || res.Wait == nil || res.Wait.Ref != "ref" || count != 0 || s.cancels != 1 || s.closes != 1 {
				t.Fatalf("wait %v %v", res.Wait, err)
			}
			a.Model.Ref, a.Model.Thinking = "new", "high"
			for range 2 {
				res, err = ext.NewRunner(d).Run(t.Context(), a, in, nil)
				if err != nil || res.Status != "completed" {
					t.Fatal(res.Status, err)
				}
			}
			want, n := "saved", 1
			if deny {
				want, n = "permission denied", 0
			}
			if count != n || len(s.inputs) != 2 || s.inputs[1].ResultName != "write" || s.opens[1].Model != "model" || s.opens[1].Thinking != "low" || s.inputs[1].Instruction != d.ApprovalResume || !slices.Equal(texts(s.inputs[1]), []string{want, d.ApprovalResume}) || s.opens[1].ThreadID != "thread" || s.opens[1].Tools.Token == s.opens[0].Tools.Token {
				t.Fatalf("wrong resume %d %v", count, texts(s.inputs[1]))
			}
		})
	}
}

func TestApprovalInstructionLifetime(t *testing.T) {
	for _, scenario := range []string{"twice", "redirect", "child"} {
		t.Run(scenario, func(t *testing.T) {
			s, a, d, in := setup(t)
			writes := 0
			register(t, a, "write", false, func(context.Context, tool.Action) (tool.Result, error) {
				writes++
				if scenario == "child" {
					return tool.Result{WaitKind: "child", Ref: "child-result"}, nil
				}
				return tool.Result{Text: "saved"}, nil
			})
			if scenario != "child" {
				var pending string
				a.Authorize = []tool.Authorizer{func(ctx context.Context, act tool.Action) (hook.Decision, error) {
					if act.ID != pending {
						pending = act.ID
						return hook.Decision{Verdict: hook.Wait, Ref: pending}, nil
					}
					return allow(ctx, act)
				}}
			}
			waits := 1
			if scenario == "twice" {
				waits = 2
			}
			s.prompt = func(ctx context.Context, ep ext.Endpoint, n int, ch chan<- ext.Event) {
				if n < waits {
					invoke(t, ep, n+1, "write")
					<-ctx.Done()
					return
				}
				reply(ch, "done")
			}
			for i := range waits {
				got, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
				if err != nil || got.Wait == nil {
					t.Fatalf("wait %d: %v", i, err)
				}
			}
			if scenario == "redirect" {
				d.Inbox = inbox(func(after int64) ([]agent.Item, int64, error) {
					return []agent.Item{agent.Text("user", "stop here")}, 1, nil
				})
			}
			got, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
			wantWrites := waits
			if scenario == "redirect" {
				wantWrites = 0
			}
			if err != nil || got.Status != "completed" || writes != wantWrites || len(s.inputs) != waits+1 {
				t.Fatal(got.Status, writes, len(s.inputs), err)
			}
			for i, input := range s.inputs {
				want := ""
				if scenario == "twice" && i > 0 {
					want = d.ApprovalResume
				}
				if input.Instruction != want {
					t.Fatalf("turn %d instruction %q, want %q", i, input.Instruction, want)
				}
			}
			if scenario == "redirect" && !slices.Equal(texts(s.inputs[1]), []string{"new input arrived before dispatch", "stop here"}) {
				t.Fatal("new user message lost")
			}
			cp, _, _, err := d.Log.Load(t.Context(), in.RunID)
			if err != nil || cp.ApprovalCall != "" {
				t.Fatal("marker survived acknowledged prompt", err)
			}
		})
	}
}

func TestUserCancellationHasNoApprovalInstruction(t *testing.T) {
	s, a, d, in := setup(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	s.prompt = func(ctx context.Context, _ ext.Endpoint, n int, ch chan<- ext.Event) {
		if n == 0 {
			stop()
			<-ctx.Done()
			return
		}
		reply(ch, "done")
	}
	if _, err := ext.NewRunner(d).Run(ctx, a, in, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := ext.NewRunner(d).Run(t.Context(), a, in, nil); err != nil || len(s.inputs) != 2 || s.inputs[1].Instruction != "" {
		t.Fatal("unexpected approval instruction after stop", err)
	}
}

func TestHostToolPermissionDoesNotAuthorizeNativeRequests(t *testing.T) {
	s, a, d, in := setup(t)
	// The host tool chain and native authorizer are independent.
	// Even a matching name and an allow-all tool chain cannot grant this.
	register(t, a, "process.exec", false, func(context.Context, tool.Action) (tool.Result, error) {
		t.Error("native request dispatched as a host tool")
		return tool.Result{}, nil
	})
	s.prompt = func(_ context.Context, _ ext.Endpoint, _ int, ch chan<- ext.Event) {
		for _, name := range []string{"process.exec", "acp.execute", "item/commandExecution/requestApproval"} {
			ch <- ext.Event{Kind: ext.Permission, RequestID: name, Operation: ext.Operation{Name: name}}
		}
		reply(ch, "done")
	}
	_, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
	if err != nil || !slices.Equal(s.answers, []ext.Decision{ext.Deny, ext.Deny, ext.Deny}) {
		t.Fatal(s.answers, err)
	}
}

func TestNativeApprovalBoundOnce(t *testing.T) {
	for _, mode := range []string{"same", "changed", "other first", "absent"} {
		t.Run(mode, func(t *testing.T) {
			s, a, d, in := setup(t)
			var ids []string
			d.Authorize = func(_ context.Context, act tool.Action) (hook.Decision, error) {
				ids = append(ids, act.ID)
				if len(ids) == 1 {
					return hook.Decision{Verdict: hook.Wait, Ref: "ask"}, nil
				}
				if ids[0] == act.ID {
					return hook.Decision{Verdict: hook.Allow}, nil
				}
				return hook.Decision{Verdict: hook.Deny}, nil
			}
			s.prompt = func(ctx context.Context, _ ext.Endpoint, n int, ch chan<- ext.Event) {
				e := ext.Event{Kind: ext.Permission, RequestID: "a", Operation: ext.Operation{Name: "run", Arguments: json.RawMessage(`{"v":1}`)}}
				if n == 0 {
					ch <- e
					<-ctx.Done()
					return
				}
				if mode == "absent" && n == 1 {
					ch <- ext.Event{Kind: ext.TurnFailed, Failure: ext.Interrupted}
					return
				}
				if mode == "other first" {
					ch <- ext.Event{Kind: ext.Permission, RequestID: "other", Operation: ext.Operation{Name: "look"}}
				}
				e.RequestID = "b"
				if mode == "changed" {
					e.Operation.Arguments = json.RawMessage(`{"v":2}`)
				}
				ch <- e
				if mode == "same" {
					e.RequestID = "c"
					ch <- e
					e.Kind = ext.ToolStarted
					ch <- e
					e.Kind = ext.ToolFinished
					ch <- e
				}
				reply(ch, "ok")
			}
			run := func() (agent.RunResult, error) { return ext.NewRunner(d).Run(t.Context(), a, in, nil) }
			res, err := run()
			if err != nil || res.Wait == nil || len(s.answers) > 0 {
				t.Fatal(err, res.Wait)
			}
			if mode == "absent" {
				if _, err = run(); !errors.Is(err, ext.Interrupted) {
					t.Fatal(err)
				}
			}
			_, err = run()
			want := []ext.Decision{ext.Deny}
			if mode == "same" {
				want = []ext.Decision{ext.AllowOnce, ext.Deny}
			}
			if mode == "other first" {
				want = []ext.Decision{ext.Deny, ext.AllowOnce}
			}
			if err != nil || !slices.Equal(s.answers, want) {
				t.Fatalf("answers %v err %v", s.answers, err)
			}
		})
	}
}
func TestFailureAndLostThread(t *testing.T) {
	for _, failure := range []ext.Failure{ext.Quota, ext.NotLoggedIn, ext.Interrupted, ext.Other} {
		t.Run(string(failure), func(t *testing.T) {
			s, a, d, in := setup(t)
			s.prompt = func(ctx context.Context, _ ext.Endpoint, n int, ch chan<- ext.Event) {
				if n == 0 {
					ch <- ext.Event{Kind: ext.MessageDone, Text: "progress"}
					ch <- ext.Event{Kind: ext.TurnFailed, Failure: failure}
					return
				}
				reply(ch, "ok")
			}
			_, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
			if !errors.Is(err, failure) || (failure == ext.Quota) != (retry.TerminalReason(err) == retry.QuotaExhausted) || s.closes != 1 {
				t.Fatalf("failure %v", err)
			}
			if failure == ext.Interrupted {
				s.missing = true
				in.Input = nil
				_, err = ext.NewRunner(d).Run(t.Context(), a, in, nil)
				if err != nil || len(s.opens) != 3 || s.opens[1].ThreadID == "" || s.opens[2].ThreadID != "" || !slices.Equal(texts(s.inputs[1]), []string{"question", "progress"}) {
					t.Fatal("failed reconstruction", err)
				}
			}
		})
	}
}

func TestHTTPWriteIsolationAndBudget(t *testing.T) {
	for _, cap := range []int{0, 5} {
		t.Run(fmt.Sprint(cap), func(t *testing.T) {
			s, a, d, in := setup(t)
			a.Budget.MaxToolCalls = cap
			var writes, active atomic.Int32
			register(t, a, "write", false, func(_ context.Context, c tool.Action) (tool.Result, error) {
				if active.Add(1) != 1 {
					t.Error("concurrent writes")
				}
				defer active.Add(-1)
				cp, _, _, err := d.Log.Load(t.Context(), in.RunID)
				if err != nil || len(cp.Pending) != 1 || cp.InFlight == nil || cp.InFlight.ID != c.ID {
					t.Error("unisolated write")
				}
				writes.Add(1)
				return tool.Result{Text: "done"}, nil
			})
			s.prompt = func(ctx context.Context, ep ext.Endpoint, _ int, ch chan<- ext.Event) {
				var group sync.WaitGroup
				for i := range max(1, cap) {
					group.Go(func() { invoke(t, ep, i, "write") })
				}
				group.Wait()
				reply(ch, "ok")
			}
			_, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
			if cap == 0 && !errors.Is(err, agent.ErrBudget) || cap != 0 && err != nil || int(writes.Load()) != cap {
				t.Fatalf("writes=%d err=%v", writes.Load(), err)
			}
		})
	}
}

func listTools(t *testing.T, ep ext.Endpoint) string {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), "POST", ep.URL, strings.NewReader(`{"jsonrpc":"2.0","id":"abc","method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer "+ep.Token)
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return ""
	}
	defer res.Body.Close()
	var raw json.RawMessage
	if err = json.NewDecoder(res.Body).Decode(&raw); err != nil {
		t.Error(err)
	}
	return string(raw)
}

const (
	loadName  = "tool.load"
	routeName = "tool.call"
	loadWire  = "tool__load"
	routeWire = "tool__call"
)

func declareGroup(t *testing.T, a *agent.Agent, target tool.Definition) {
	t.Helper()
	target.DeferredNamespace = "group"
	target.Advertise = func(ctx context.Context) bool {
		return slices.ContainsFunc(agent.Current(ctx).Items, func(it agent.Item) bool { return it.LoadedNamespace == "group" })
	}
	err := a.Registry.RegisterAll([]tool.Definition{{
		Tool: tool.Specification(loadName, nil), Discovery: true, Version: "v", Annotations: tool.Annotations{Idempotent: true},
		Handler: func(context.Context, tool.Action) (tool.Result, error) {
			return tool.Result{LoadedNamespace: "group", Text: `{"functions":[{"name":"` + target.Name + `"}]}`}, nil
		},
	}, target})
	if err != nil {
		t.Fatal(err)
	}
}

func TestHTTPNamespaceVisibilityAndHooks(t *testing.T) {
	s, a, d, in := setup(t)
	a.Tools = []string{loadName, "group.*"}
	var pre, post atomic.Int32
	for _, event := range []hook.Event{hook.PreToolUse, hook.PostToolUse} {
		a.Hooks = append(a.Hooks, hook.Hook{Event: event, Handler: func(_ context.Context, p hook.Payload) (hook.Decision, error) {
			if p.Tool != loadName && (p.Tool != "group.read" || string(p.Arguments) != `{"x":1}`) {
				t.Error("wrong hook target", p.Tool)
			}
			if p.Event == hook.PreToolUse {
				pre.Add(1)
			} else {
				post.Add(1)
			}
			return hook.Decision{Verdict: hook.Next}, nil
		}})
	}
	declareGroup(t, a, tool.Definition{Tool: tool.Specification("group.read", nil), Version: "v", Limit: 3, Annotations: tool.Annotations{ReadOnly: true},
		Bind: func(raw json.RawMessage) (string, string, error) {
			if string(raw) != `{"x":1}` {
				return "", "", errors.New("invalid x")
			}
			return "", "", nil
		}, Handler: func(ctx context.Context, a tool.Action) (tool.Result, error) {
			if _, ok := ctx.Deadline(); !ok || a.Name != "group.read" || !a.Annotations.ReadOnly {
				t.Error("wrong tool or timeout")
			}
			return tool.Result{Text: "truncated"}, nil
		}})
	register(t, a, "private", true, func(context.Context, tool.Action) (tool.Result, error) {
		t.Error("hidden tool ran")
		return tool.Result{}, nil
	})
	s.prompt = func(_ context.Context, ep ext.Endpoint, _ int, ch chan<- ext.Event) {
		before := listTools(t, ep)
		if strings.Contains(before, "private") || strings.Contains(before, "group__read") || !strings.Contains(before, routeWire) {
			t.Error("wrong base catalog")
		}
		const args = `{"name":"group.read","arguments":{"x":1}}`
		for i, tc := range []struct{ args, hint string }{
			{args, "group"},
			{`{"name":"group.group.read","arguments":{"x":1}}`, `正确名称是 "group.read"`},
			{`{"name":"private","arguments":{}}`, "无权限"},
			{`{"name":"group.private","arguments":{}}`, "无权限"},
			{`{"name":"tool.call","arguments":{}}`, "自身"},
			{`{"name":"group.read","arguments":"{}"}`, "参数对象"},
			{`{"name":"group.read","arguments":null}`, "参数对象"},
			{`{"name":"group.read","arguments":{},"extra":true}`, "参数对象"},
		} {
			if got := invokeArgs(t, ep, i+1, routeWire, tc.args, true); !strings.Contains(got, tc.hint) {
				t.Error(got)
			}
		}
		got := invokeArgs(t, ep, 9, loadWire, `{"paths":["group"]}`, false)
		if !strings.Contains(got, routeName) || !strings.Contains(got, `"name":"group.read"`) || listTools(t, ep) != before {
			t.Error("missing route hint or changed catalog", got)
		}
		if got := invokeArgs(t, ep, 10, routeWire, `{"name":"group.read","arguments":{}}`, true); !strings.Contains(got, "invalid arguments") {
			t.Error(got)
		}
		for range 2 {
			if got := invokeArgs(t, ep, 11, routeWire, args, false); got != "tru" {
				t.Error("result limit", got)
			}
		}
		reply(ch, "ok")
	}
	if _, err := ext.NewRunner(d).Run(t.Context(), a, in, nil); err != nil || pre.Load() != 2 || post.Load() != 2 {
		t.Fatal(pre.Load(), post.Load(), err)
	}
	cp, items, _, err := d.Log.Load(t.Context(), in.RunID)
	if err != nil || cp.ToolCalls != 3 || cp.Versions[routeName] != "" || cp.Versions["group.read"] != "v" {
		t.Fatal("wrong budget or versions", err)
	}
	var events []string
	for _, it := range items {
		if it.Event != nil && it.Event.Tool != "" {
			events = append(events, it.Event.Tool)
		}
		if strings.Contains(it.Text(), routeName) {
			t.Fatal("transport metadata in journal")
		}
	}
	if !slices.Equal(events, []string{loadName, loadName, "group.read", "group.read", "group.read", "group.read"}) {
		t.Fatal("unexpected tool events", events)
	}
}

func TestForwardedApprovalRestart(t *testing.T) {
	s, a, d, in := setup(t)
	var writes atomic.Int32
	declareGroup(t, a, tool.Definition{Tool: tool.Specification("group.write", nil), Version: "v", Annotations: tool.Annotations{Destructive: true},
		Handler: func(_ context.Context, act tool.Action) (tool.Result, error) {
			writes.Add(1)
			return tool.Result{Text: "saved"}, nil
		}})
	var pending tool.Action
	a.Authorize = []tool.Authorizer{func(ctx context.Context, act tool.Action) (hook.Decision, error) {
		if act.Name == loadName {
			return allow(ctx, act)
		}
		if act.Name != "group.write" || act.Arguments != `{"x":1}` || !act.Annotations.Destructive {
			t.Error("approval not bound to target")
		}
		if pending.ID == "" {
			pending = act
			return hook.Decision{Verdict: hook.Wait, Ref: "ref"}, nil
		}
		if act.ToolCall != pending.ToolCall || act.Step != pending.Step || act.Version != pending.Version {
			t.Error("changed approval identity")
		}
		return allow(ctx, act)
	}}
	var catalog string
	s.prompt = func(ctx context.Context, ep ext.Endpoint, n int, ch chan<- ext.Event) {
		if n == 0 {
			catalog = listTools(t, ep)
			invokeArgs(t, ep, 1, loadWire, `{"paths":["group"]}`, false)
			if got := invokeArgs(t, ep, 2, routeWire, `{"name":"group.write","arguments":{"x":1}}`, true); got != "waiting" {
				t.Error(got)
			}
			<-ctx.Done()
			return
		}
		if catalog != listTools(t, ep) || ep.WireName(s.inputs[n].ResultVia) != routeWire {
			t.Error("wrong resumed catalog or receipt route")
		}
		reply(ch, "done")
	}
	res, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
	if err != nil || res.Wait == nil || writes.Load() != 0 {
		t.Fatal("missing approval", err)
	}
	cp, _, _, err := d.Log.Load(t.Context(), in.RunID)
	if err != nil || len(cp.Pending) != 1 || cp.Pending[0] != pending.ToolCall {
		t.Fatal("wrong pending action", err)
	}
	for range 2 {
		res, err = ext.NewRunner(d).Run(t.Context(), a, in, nil)
		if err != nil || res.Status != "completed" {
			t.Fatal("resume", err)
		}
	}
	if writes.Load() != 1 || len(s.inputs) != 2 || s.inputs[1].ResultName != "group.write" || s.inputs[1].Instruction != d.ApprovalResume || !slices.Equal(texts(s.inputs[1]), []string{"saved", d.ApprovalResume}) {
		t.Fatal("wrong restored receipt")
	}
}

func TestForwardedWriteRecoversWithoutRedispatch(t *testing.T) {
	s, a, d, in := setup(t)
	var writes, recovered int
	var original llm.ToolCall
	declareGroup(t, a, tool.Definition{
		Tool: tool.Specification("group.write", nil), Version: "v", Annotations: tool.Annotations{Destructive: true},
		Handler: func(_ context.Context, act tool.Action) (tool.Result, error) {
			writes++
			original = act.ToolCall
			return tool.Result{}, ext.Interrupted
		},
		Recover: func(_ context.Context, call tool.Call) (tool.Result, bool, error) {
			recovered++
			if call.ToolCall != original || call.Name != "group.write" || call.Arguments != `{"x":1}` {
				t.Error("wrong recovery identity")
			}
			return tool.Result{Text: "recovered"}, true, nil
		},
	})
	s.prompt = func(ctx context.Context, ep ext.Endpoint, n int, ch chan<- ext.Event) {
		if n == 0 {
			invokeArgs(t, ep, 1, loadWire, `{"paths":["group"]}`, false)
			invokeArgs(t, ep, 2, routeWire, `{"name":"group.write","arguments":{"x":1}}`, true)
			<-ctx.Done()
			return
		}
		reply(ch, "done")
	}
	if _, err := ext.NewRunner(d).Run(t.Context(), a, in, nil); !errors.Is(err, ext.Interrupted) {
		t.Fatal("expected interruption", err)
	}
	if _, err := ext.NewRunner(d).Run(t.Context(), a, in, nil); err != nil {
		t.Fatal(err)
	}
	if writes != 1 || recovered != 1 || len(s.inputs) != 2 || s.inputs[1].ResultVia != routeName || s.inputs[1].ResultName != "group.write" || !slices.Equal(texts(s.inputs[1]), []string{"recovered"}) {
		t.Fatal("lost receipt or repeated write", writes, recovered)
	}
}

func TestFixedCatalogWithoutDiscovery(t *testing.T) {
	s, a, d, in := setup(t)
	var ready atomic.Bool
	register(t, a, "plan", false, func(context.Context, tool.Action) (tool.Result, error) {
		ready.Store(true)
		return tool.Result{Text: "planned"}, nil
	})
	if err := a.Registry.Register(tool.Definition{Tool: tool.Specification("write", nil), Version: "v",
		Advertise: func(context.Context) bool { return ready.Load() },
		Handler:   func(context.Context, tool.Action) (tool.Result, error) { return tool.Result{Text: "saved"}, nil },
	}); err != nil {
		t.Fatal(err)
	}
	s.prompt = func(_ context.Context, ep ext.Endpoint, _ int, ch chan<- ext.Event) {
		before := listTools(t, ep)
		if strings.Contains(before, routeWire) || !strings.Contains(before, `"name":"write"`) {
			t.Error("wrong phase catalog")
		}
		invokeArgs(t, ep, 1, "write", "{}", true)
		invokeArgs(t, ep, 2, "plan", "{}", false)
		if got := invokeArgs(t, ep, 3, "write", "{}", false); got != "saved" || listTools(t, ep) != before {
			t.Error("phase transition lost", got)
		}
		reply(ch, "ok")
	}
	if _, err := ext.NewRunner(d).Run(t.Context(), a, in, nil); err != nil {
		t.Fatal(err)
	}
}

func TestFinalProjectionAndRepair(t *testing.T) {
	s, a, d, in := setup(t)
	declareGroup(t, a, tool.Definition{Tool: tool.Specification("group.read", nil), Version: "v", Handler: func(context.Context, tool.Action) (tool.Result, error) {
		t.Error("forbidden")
		return tool.Result{}, nil
	}})
	a.Budget.MaxSteps = 1
	a.Output = &agent.OutputSpec{Final: &agent.FinalPolicy{Prompts: []prompt.Block{{Body: "decide"}}, Repair: []prompt.Block{{Body: "repair"}}, Attempts: 2, Choice: llm.ToolChoice{Mode: "none"}, Project: func(ctx context.Context, v agent.Snapshot) ([]agent.Item, error) {
		if v.Items[len(v.Items)-1].Role != "assistant" {
			t.Fatal("lost projection input")
		}
		return []agent.Item{agent.Text("user", "selected")}, nil
	}}, Validate: func(ctx context.Context, v agent.Item) (agent.Validation, error) {
		cp := agent.Current(ctx).Cursor
		if !cp.Finalizing {
			return agent.Validation{Finalize: true}, nil
		}
		if cp.FinalAttempts == 1 {
			return agent.Validation{Hint: "again"}, nil
		}
		return agent.Validation{}, nil
	}}
	s.prompt = func(_ context.Context, ep ext.Endpoint, n int, ch chan<- ext.Event) {
		if (n == 0) != (ep.URL != "") || n == 0 && !strings.Contains(listTools(t, ep), routeWire) {
			t.Error("wrong tool scope")
		}
		reply(ch, fmt.Sprint(n))
	}
	got, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
	if err != nil || got.Final[0].Text() != "2" || len(s.opens) != 3 || s.opens[1].ThreadID != "thread" || s.opens[1].System != "decide" || !strings.Contains(s.opens[2].System, "repair") || !slices.Equal(texts(s.inputs[1]), []string{"selected"}) {
		t.Fatal("final policy", err)
	}
}

func TestInterruptedRetryScope(t *testing.T) {
	for _, mode := range []string{"retry", "visible", "effect", "quota"} {
		t.Run(mode, func(t *testing.T) {
			s, a, d, in := setup(t)
			a.Budget.Retries = retry.RetryPolicy{retry.RetryProvider: 1}
			a.Budget.MaxSteps = 1
			register(t, a, "write", false, func(context.Context, tool.Action) (tool.Result, error) { return tool.Result{Text: "saved"}, nil })
			s.prompt = func(_ context.Context, ep ext.Endpoint, n int, ch chan<- ext.Event) {
				if n > 0 {
					reply(ch, "ok")
					return
				}
				if mode == "visible" {
					ch <- ext.Event{Kind: ext.TextDelta, Text: "part"}
				}
				if mode == "effect" {
					invoke(t, ep, 1, "write")
				}
				if mode == "quota" {
					ch <- ext.Event{Kind: ext.TurnFailed, Failure: ext.Quota}
				}
			}
			got, err := ext.NewRunner(d).Run(t.Context(), a, in, func(agent.Event) error { return nil })
			if mode == "retry" {
				if err != nil || got.Status != "completed" || len(s.opens) != 2 || s.opens[1].ThreadID != "thread" || len(s.inputs[1].Messages) != 0 {
					t.Fatal(got.Status, err)
				}
			} else if err == nil || len(s.opens) != 1 {
				t.Fatal("unsafe retry", err)
			}
		})
	}
}

func TestStableDeclarations(t *testing.T) {
	for _, proposal := range []bool{true, false} {
		s, a, d, in := setup(t)
		var definitions []llm.Tool
		for _, name := range []string{"z", "alpha", "mid"} {
			spec := tool.Specification(name, []tool.Field{tool.Required("z"), tool.Required("a")})
			definitions = append(definitions, spec)
			if err := a.Registry.Register(tool.Definition{Tool: spec, Version: "1", Annotations: tool.Annotations{ReadOnly: true}, Handler: func(context.Context, tool.Action) (tool.Result, error) { return tool.Result{}, agent.ErrBudget }}); err != nil {
				t.Fatal(err)
			}
		}
		if proposal {
			a.Output = &agent.OutputSpec{Proposal: definitions}
		}
		s.prompt = func(_ context.Context, ep ext.Endpoint, _ int, ch chan<- ext.Event) {
			first := listTools(t, ep)
			for range 8 {
				if listTools(t, ep) != first {
					t.Error("unstable tools/list")
				}
			}
			alpha, mid, z := strings.Index(first, `"name":"alpha"`), strings.Index(first, `"name":"mid"`), strings.Index(first, `"name":"z"`)
			if alpha < 0 || alpha >= mid || mid >= z || !strings.Contains(first, `"properties":{"a":{"type":"string"},"z":{"type":"string"}}`) || !strings.Contains(first, `"required":["z","a"]`) {
				t.Error(first)
			}
			reply(ch, "ok")
		}
		if _, err := ext.NewRunner(d).Run(t.Context(), a, in, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMCPIntermediateBeforeDispatch(t *testing.T) {
	for _, final := range []string{"", "done"} {
		t.Run("final="+final, func(t *testing.T) {
			s, a, d, in := setup(t)
			var order []string
			a.Hooks = append(a.Hooks, hook.Hook{Event: hook.Intermediate, Handler: func(_ context.Context, e hook.Payload) (hook.Decision, error) {
				if e.Step <= 0 {
					t.Error("missing journal sequence")
				}
				order = append(order, e.Text)
				return hook.Decision{}, nil
			}})
			register(t, a, "send", false, func(_ context.Context, _ tool.Action) (tool.Result, error) {
				order = append(order, "card")
				return tool.Result{Text: "ok"}, nil
			})
			s.prompt = func(ctx context.Context, ep ext.Endpoint, _ int, ch chan<- ext.Event) {
				ch <- ext.Event{Kind: ext.TextDelta, Text: "first"}
				ch <- ext.Event{Kind: ext.MessageDone, Text: "first"}
				invoke(t, ep, 1, "send")
				ch <- ext.Event{Kind: ext.TextDelta, Text: "second"}
				ch <- ext.Event{Kind: ext.MessageDone}
				invoke(t, ep, 2, "send")
				if final != "" {
					ch <- ext.Event{Kind: ext.MessageDone, Text: final}
				}
				ch <- ext.Event{Kind: ext.TurnDone}
			}
			result, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
			if err != nil || len(result.Final) != 1 || result.Final[0].Text() != final || !slices.Equal(order, []string{"first", "card", "second", "card"}) {
				t.Fatal(err, result.Final, order)
			}
		})
	}
}
