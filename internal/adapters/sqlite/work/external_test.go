package work_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/agent/toolserver"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/dispatch"
	ext "github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

type restartDriver struct {
	ext.Thread
	ep                      ext.Endpoint
	seen                    string
	closeCount, cancelCount int
}

func (d *restartDriver) Open(_ context.Context, spec ext.ThreadSpec) (ext.Thread, error) {
	d.ep = spec.Tools
	return d, nil
}
func (*restartDriver) ID() string                     { return "pinned" }
func (d *restartDriver) Close() error                 { d.closeCount++; return nil }
func (d *restartDriver) Cancel(context.Context) error { d.cancelCount++; return nil }
func (d *restartDriver) Prompt(ctx context.Context, in ext.Input) (<-chan ext.Event, error) {
	ch := make(chan ext.Event, 2)
	if len(in.Messages) > 0 && in.Messages[0].Role == "tool" {
		d.seen = in.Messages[0].Text()
		ch <- ext.Event{Kind: ext.MessageDone, Text: "finished"}
		ch <- ext.Event{Kind: ext.TurnDone}
		return ch, nil
	}
	req, err := http.NewRequestWithContext(ctx, "POST", d.ep.URL, strings.NewReader(`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"operation"},"id":1}`))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+d.ep.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	go func() {
		defer close(ch)
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			res.Body.Close()
		}
	}()
	return ch, nil
}

type lostCommit struct{ agent.RunLog }

func (l lostCommit) Commit(ctx context.Context, lease job.Lease, id string, b []agent.Item, cp agent.Checkpoint) error {
	if len(b) > 0 && b[0].Role == "tool" {
		return job.ErrLease
	}
	return l.RunLog.Commit(ctx, lease, id, b, cp)
}

func TestExternalSQLiteRestart(t *testing.T) {
	for _, mode := range []string{"read", "write", "receipted", "approval"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			primary, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			_, err = s.Submit(ctx, workdata.Submission{SessionID: primary.ID, Text: "one", Model: "fixture"})
			sqltest.Require(t, err)
			work, err := s.Claim(ctx, "first", time.Minute)
			sqltest.Require(t, err)
			id := work.ID
			in := agent.RunInput{RunID: id, Lease: job.Lease{JobID: id, Owner: work.Owner, Generation: work.Generation}, Input: []agent.Item{agent.Text("user", "one")}}
			d := &restartDriver{}
			count := 0
			reg := tool.NewRegistry()
			sqltest.Require(t, reg.Register(tool.Definition{Tool: llm.Tool{Name: "operation", Parameters: json.RawMessage("{}")}, Version: "v",
				Annotations: tool.Annotations{ReadOnly: mode == "read", Destructive: mode != "read"},
				Handler: func(context.Context, tool.Action) (tool.Result, error) {
					count++
					if count == 1 && (mode == "write" || mode == "read") {
						return tool.Result{}, ext.Interrupted
					}
					return tool.Result{Text: "result"}, nil
				}}))
			var pending string
			a := &agent.Agent{ID: "fixture", Model: agent.Model{Ref: "fixture"}, Tools: []string{"operation"}, Budget: agent.Budget{MaxAttempts: 3, MaxToolCalls: 1},
				Authorize: []tool.Authorizer{func(_ context.Context, v tool.Action) (hook.Decision, error) {
					if mode == "approval" {
						if pending == "" {
							pending = v.ID
							return hook.Decision{Verdict: hook.Wait, Ref: "approval"}, nil
						}
						if v.ID != pending {
							t.Error("new approval identity")
						}
					}
					return hook.Decision{Verdict: hook.Allow}, nil
				}}}
			run := func(name string, log agent.RunLog) (agent.RunResult, error) {
				engine := ext.NewRunner(ext.Deps{Name: "original", Driver: d, Server: toolserver.Server{}, Log: log, Tools: tool.NewExecutor(reg, sqlite.Receipts{Store: s})})
				entry := dispatch.Entry(map[string]agent.Engine{"original": engine}, func(string) string { return name }, s)
				return entry(ctx, a, in, nil)
			}
			var log agent.RunLog = s
			if mode == "receipted" {
				log = lostCommit{s}
			}
			out, err := run("original", log)
			switch mode {
			case "approval":
				if err != nil || out.Wait == nil || count != 0 {
					t.Fatal("approval", err)
				}
			case "receipted":
				if !errors.Is(err, job.ErrLease) {
					t.Fatal(err)
				}
			default:
				if !errors.Is(err, ext.Interrupted) {
					t.Fatal(err)
				}
			}
			cp, _, ok, err := s.Load(ctx, id)
			if err != nil || !ok || cp.Runtime != "original" || len(cp.Pending) != 1 || (cp.InFlight == nil) != (mode == "approval") || d.closeCount != 1 || d.cancelCount != 1 {
				t.Fatalf("lost pending call or cleanup: %v", err)
			}
			out, err = run("replacement", s)
			if mode == "write" {
				if !errors.Is(err, agent.ErrUncertain) || count != 1 || d.closeCount != 1 {
					t.Fatal("unsafe retry", count, err)
				}
				return
			}
			want := 1
			if mode == "read" {
				want = 2
			}
			if err != nil || count != want || out.Status != "completed" || d.seen != "result" {
				t.Fatalf("count %d status %s input %q err %v", count, out.Status, d.seen, err)
			}
		})
	}
}
