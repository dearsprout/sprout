package external_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	ext "github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestHTTPOutputTools(t *testing.T) {
	for _, mode := range []string{"proposal", "terminal", "silent", "correction"} {
		t.Run(mode, func(t *testing.T) {
			s, a, d, in := setup(t)
			var handled, validated int
			name := "finish"
			register(t, a, name, false, func(context.Context, tool.Action) (tool.Result, error) {
				handled++
				return tool.Result{Text: `{"finish":true}`}, nil
			})
			o := &agent.OutputSpec{TerminalTool: name, Validate: func(ctx context.Context, it agent.Item) (agent.Validation, error) {
				validated++
				if len(it.Calls()) != 1 || it.Calls()[0].Name != name {
					t.Error("missing submission")
				}
				if mode == "correction" && validated == 1 {
					return agent.Validation{Hint: "try again"}, nil
				}
				return agent.Validation{Structured: json.RawMessage(`{"ok":true}`)}, nil
			}}
			if mode == "proposal" {
				a.Budget.MaxToolCalls = 0
				o.Proposal = []llm.Tool{{Name: name, Parameters: json.RawMessage("{}")}}
				o.TerminalTool = ""
			}
			if mode == "silent" {
				o = &agent.OutputSpec{SilentTool: name}
			}
			a.Output = o
			s.prompt = func(ctx context.Context, ep ext.Endpoint, n int, ch chan<- ext.Event) {
				invoke(t, ep, n+1, name)
				<-ctx.Done()
			}
			res, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
			if err != nil || res.Status != "completed" {
				t.Fatal(res.Status, err)
			}
			if mode == "silent" {
				if handled != 1 || res.Final[0].Text() != "" {
					t.Fatal("silent completion")
				}
			} else if handled != 0 || string(res.Structured) != `{"ok":true}` {
				t.Fatal("unexpected dispatch", handled)
			}
			if mode == "proposal" && len(res.Final[0].Calls()) != 1 {
				t.Fatal("lost proposal")
			}
			if mode == "correction" && (len(s.inputs) != 2 || !slices.Equal(texts(s.inputs[1]), []string{"try again"})) {
				t.Fatal("correction missing")
			}
		})
	}
}
func TestValidationReviewAndRevision(t *testing.T) {
	for _, mode := range []string{"schema", "revision", "invalid", "attempts", "review", "reject", "input"} {
		t.Run(mode, func(t *testing.T) {
			s, a, d, in := setup(t)
			a.Output = &agent.OutputSpec{}
			checked := false
			switch mode {
			case "schema":
				a.Output.Schema = json.RawMessage(`{"type":"object"}`)
			case "revision":
				a.Output.DuplicateText = "old"
				a.Output.DuplicateHint = "revise"
			case "invalid", "attempts":
				a.Output.Validate = func(context.Context, agent.Item) (agent.Validation, error) { return agent.Validation{Hint: "fix"}, nil }
				if mode == "attempts" {
					a.Budget.MaxAttempts = 1
				} else {
					a.Budget.MaxCorrections = 2
				}
			case "review", "reject":
				a.ReviewOutput = []agent.OutputReviewer{func(ctx context.Context, r agent.OutputReview) (hook.Decision, error) {
					if r.Message.Text() != "old" {
						t.Fatal("partial review")
					}
					checked = true
					if mode == "reject" {
						return hook.Decision{Verdict: hook.Deny}, nil
					}
					return hook.Decision{Verdict: hook.Allow}, nil
				}}
			case "input":
				a.ReviewInput = []agent.InputReviewer{func(context.Context, agent.InputReview) (hook.Decision, error) {
					return hook.Decision{Verdict: hook.Deny}, nil
				}}
			}
			s.prompt = func(_ context.Context, _ ext.Endpoint, n int, ch chan<- ext.Event) {
				if n == 0 {
					ch <- ext.Event{Kind: ext.TextDelta, Text: "o"}
					ch <- ext.Event{Kind: ext.TextDelta, Text: "ld"}
					reply(ch, "old")
					return
				}
				reply(ch, `{"new":1}`)
			}
			var public string
			out, err := ext.NewRunner(d).Run(t.Context(), a, in, func(e agent.Event) error {
				if e.Kind == agent.TextDelta {
					if (mode == "review" || mode == "reject") && !checked {
						t.Error("unreviewed output")
					}
					public += e.Text
				}
				return nil
			})
			switch mode {
			case "invalid":
				var bad *agent.OutputError
				if !errors.As(err, &bad) || bad.Hint != "fix" || len(s.inputs) != 2 {
					t.Fatal(err)
				}
			case "attempts":
				if !errors.Is(err, agent.ErrBudget) || len(s.inputs) != 1 {
					t.Fatal(err)
				}
			case "input", "reject":
				if !errors.Is(err, agent.ErrReview) || public != "" || mode == "input" && len(s.inputs) > 0 {
					t.Fatal(err, public)
				}
			default:
				if err != nil || len(s.opens) != 1 {
					t.Fatal(err)
				}
				if mode == "schema" && (string(out.Structured) != `{"new":1}` || !slices.Equal(s.inputs[0].Schema, a.Output.Schema) || !slices.Equal(texts(s.inputs[1]), []string{"invalid structured output"})) {
					t.Fatal("invalid schema contract")
				}
				if mode == "revision" && (strings.Contains(public, "old") || !slices.Equal(texts(s.inputs[1]), []string{"revise"})) {
					t.Fatal(public)
				}
				if mode == "review" && public != "old" {
					t.Fatal(public)
				}
			}
		})
	}
}

type local struct{ closed bool }

func (l *local) Open(context.Context, ext.ToolHost) (ext.ToolListener, error) { return l, nil }
func (*local) Endpoint() ext.Endpoint                                         { return ext.Endpoint{} }
func (l *local) Close() error                                                 { l.closed = true; return nil }

type inbox func(int64) ([]agent.Item, int64, error)

func (i inbox) Since(_ context.Context, _ string, after int64) ([]agent.Item, int64, error) {
	return i(after)
}

func TestLiveInput(t *testing.T) {
	for _, unsupported := range []bool{true, false} {
		t.Run(fmt.Sprint(unsupported), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, a, d, in := setup(t)
				d.Server = &local{}
				a.Budget.Timeout = time.Minute
				a.Output = &agent.OutputSpec{Schema: json.RawMessage("{}"), Validate: func(context.Context, agent.Item) (agent.Validation, error) { return agent.Validation{}, nil }}
				source := func(text string) inbox {
					return func(after int64) ([]agent.Item, int64, error) {
						if len(s.inputs) == 0 || after > 0 {
							return nil, after, nil
						}
						return []agent.Item{agent.Text("user", text)}, 1, nil
					}
				}
				d.Inbox = source("first")
				a.Sources = []agent.Inbox{source("second")}
				seen := make(chan struct{})
				s.steer = func(input ext.Input) error {
					if len(input.Schema) != 0 || len(s.inputs[0].Schema) == 0 {
						t.Fatal("turn options leaked into steering")
					}
					cp, items, _, err := d.Log.Load(t.Context(), in.RunID)
					if err != nil || cp.InboxSeq != 1 || cp.Offsets["1"] != 1 || items[len(items)-1].Text() != "second" || !slices.Equal(texts(input), []string{"first", "second"}) {
						t.Fatal("cursor not committed together")
					}
					close(seen)
					if unsupported {
						return ext.ErrSteerUnsupported
					}
					return nil
				}
				s.prompt = func(ctx context.Context, _ ext.Endpoint, n int, ch chan<- ext.Event) {
					if n == 0 {
						select {
						case <-seen:
						case <-ctx.Done():
							return
						}
					}
					reply(ch, "ok")
				}
				out, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
				if err != nil || out.Status != "completed" || (len(s.inputs) == 2) != unsupported {
					t.Fatal(len(s.inputs), err)
				}
				if unsupported && !slices.Equal(texts(s.inputs[1]), []string{"first", "second"}) {
					t.Fatal("lost next input")
				}
			})
		})
	}
}

type durableLog struct{ agent.MemoryLog }

func (*durableLog) TryThread(string, string) (func(), bool) { return func() {}, true }
func (*durableLog) LookupThread(context.Context, string, string) (agent.ThreadRecord, error) {
	return agent.ThreadRecord{}, nil
}

func TestLiveGuidanceWaitsForPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, a, d, in := setup(t)
		d.Server, d.Log = &local{}, &durableLog{}
		in.Thread = &agent.ThreadInput{Key: "scope"}
		admitted := make(chan struct{})
		d.Inbox = inbox(func(after int64) ([]agent.Item, int64, error) {
			if len(s.inputs) == 0 || after > 0 {
				return nil, after, nil
			}
			it := agent.Text("system", "result").WithQuoted(true)
			it.Guidance = []prompt.Block{{ID: "notice", Body: "handle result"}}
			close(admitted)
			return []agent.Item{it}, 1, nil
		})
		s.steer = func(ext.Input) error {
			t.Error("guided input steered without instructions")
			return ext.ErrSteerUnsupported
		}
		s.prompt = func(_ context.Context, _ ext.Endpoint, n int, ch chan<- ext.Event) {
			if n == 0 {
				<-admitted
			}
			reply(ch, "ok")
		}
		_, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
		if err != nil || len(s.opens) != 1 || len(s.inputs) != 2 || !strings.Contains(s.inputs[1].Instruction, "[guide/notice] handle result") || len(s.inputs[1].Messages) != 2 {
			t.Fatal(err, s.inputs)
		}
	})
}

func TestCleanup(t *testing.T) {
	for _, timeout := range []bool{true, false} {
		t.Run(fmt.Sprint(timeout), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, a, d, in := setup(t)
				l := &local{}
				d.Server = l
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				a.Budget.Timeout = time.Hour
				s.prompt = func(ctx context.Context, _ ext.Endpoint, _ int, ch chan<- ext.Event) {
					if !timeout {
						cancel()
					}
					<-ctx.Done()
				}
				_, err := ext.NewRunner(d).Run(ctx, a, in, nil)
				want := context.Canceled
				if timeout {
					want = context.DeadlineExceeded
				}
				if !errors.Is(err, want) || !l.closed || s.cancels != 1 || s.closes != 1 {
					t.Fatal(err, s.cancels, s.closes, l.closed)
				}
			})
		})
	}
}

type images []byte

func (i images) Image(context.Context, string) (llm.Image, error) {
	return llm.Image{Data: i, MediaType: "image/png"}, nil
}
func TestImageDigest(t *testing.T) {
	for _, valid := range []bool{true, false} {
		s, a, d, in := setup(t)
		data := images("pixel")
		d.Attachments = data
		digest := fmt.Sprintf("%x", sha256.Sum256(data))
		if !valid {
			digest = "mismatch"
		}
		in.Input[0].Parts = append(in.Input[0].Parts, llm.Part{Type: "image", Image: &llm.Image{SHA256: digest}})
		s.prompt = func(_ context.Context, _ ext.Endpoint, _ int, ch chan<- ext.Event) { reply(ch, "ok") }
		_, err := ext.NewRunner(d).Run(t.Context(), a, in, nil)
		if valid && (err != nil || !slices.Equal(s.inputs[0].Messages[0].Parts[1].Image.Data, []byte(data))) || !valid && (err == nil || len(s.inputs) != 0) {
			t.Fatal(valid, err)
		}
	}
}

type forbiddenStore struct{ tool.ReceiptStore }

func TestVolatile(t *testing.T) {
	s, a, d, in := setup(t)
	in.Volatile = true
	a.Receipts = forbiddenStore{}
	d.Tools = tool.NewExecutor(a.Registry, forbiddenStore{})
	d.Inbox = inbox(func(int64) ([]agent.Item, int64, error) { t.Fatal("durable inbox"); return nil, 0, nil })
	register(t, a, "read", true, func(context.Context, tool.Action) (tool.Result, error) { return tool.Result{Text: "ok"}, nil })
	s.prompt = func(_ context.Context, ep ext.Endpoint, _ int, ch chan<- ext.Event) {
		invoke(t, ep, 1, "read")
		reply(ch, "ok")
	}
	if _, err := ext.NewRunner(d).Run(t.Context(), a, in, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, found, err := d.Log.Load(t.Context(), in.RunID); err != nil || found {
		t.Fatal("durable log", err)
	}
}
