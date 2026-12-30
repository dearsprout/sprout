package process_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	processrun "github.com/dearsprout/sprout/internal/features/process"
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestProcessRegistrationAgentProtocols(t *testing.T) {
	for _, protocol := range []string{"chat", "responses"} {
		t.Run(protocol, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			host := newControlHost()
			controls, e := processrun.Open(ctx, host, s)
			sqltest.Require(t, e)
			w, o, _ := controlFixture(t, s, "process.write")
			host.seed(o, "running")
			cp := sqltest.RunFixture{Version: 1,
				System:   "local controlled process registration QA",
				Messages: []runagent.Item{runagent.Text("user", "send the already owned process a literal line and close stdin")},
			}
			data, _ := json.Marshal(cp)
			sqltest.Require(t, sqltest.CommitFixture(s, ctx, w, data))
			sqltest.ExpireDelegationLease(t, s, ctx, w.ID)
			var rounds atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				step := rounds.Add(1)
				var body map[string]any
				if sqltest.DecodeModelFixture(req.Body, &body) != nil {
					t.Error("bad provider request")
					rw.WriteHeader(500)
					return
				}
				if step > 3 {
					t.Error("unexpected model round", step)
					rw.WriteHeader(500)
					return
				}
				names := map[string]bool{}
				for _, item := range body["tools"].([]any) {
					m := item.(map[string]any)
					if protocol == "chat" {
						m = m["function"].(map[string]any)
					}
					name := m["name"].(string)
					names[name] = true
					if strings.HasPrefix(name, "process_") {
						t.Error("unexpected provider name", name)
					}
				}
				if step == 1 && (len(names) != 20 || !names["alarm.create"] || !names["alarm.list"] || !names["alarm.cancel"] || !names["chat.react"] || !names["skill.open"] || !names["skill.read"] || !names["process.exec"] || !names["widget.create"] || !names["widget.read"] || !names["widget.revise"] || !names["tracking.create"] || !names["tracking.update"] || names["goal.create"] || !names["memory.get"] || !names["memory.search"] || !names[discovery.LoadToolNamespace]) {
					t.Error("eager process schemas", names)
				}
				if step > 1 && !names["process.write"] {
					t.Error("namespace did not load", names)
				}
				if step == 3 {
					raw, _ := json.Marshal(body)
					if !strings.Contains(string(raw), `\"status\":\"ok\"`) || !strings.Contains(string(raw), `\"bytesWritten\":4`) {
						t.Error("lost exact control output", string(raw))
					}
					// The synthetic process exits on EOF, settling the pre-existing obligation.
					if e := s.SettleProcessInline(ctx, completionFor(o)); e != nil {
						t.Error(e)
					}
				}
				name, args, callID := discovery.LoadToolNamespace, `{"paths":["process"]}`, "load-process"
				if step == 2 {
					name, callID = "process.write", "write-process"
					b, _ := json.Marshal(map[string]any{"session_id": hostport.ProcessID(o), "data": "  x\n", "eof": true})
					args = string(b)
				}
				rw.Header().Set("Content-Type", "application/json")
				if protocol == "chat" {
					message := map[string]any{"role": "assistant", "content": "process flow done"}
					finish := "stop"
					if step < 3 {
						finish = "tool_calls"
						message["content"] = ""
						message["tool_calls"] = []any{map[string]any{"id": callID, "type": "function", "function": map[string]any{"name": name, "arguments": args}}}
					}
					json.NewEncoder(rw).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": finish, "message": message}}})
				} else {
					item := map[string]any{"type": "message", "id": "final", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "process flow done"}}}
					if step < 3 {
						item = map[string]any{"type": "function_call", "id": "fc-" + callID, "call_id": callID, "name": name, "arguments": args}
					}
					json.NewEncoder(rw).Encode(map[string]any{"status": "completed", "output": []any{item}})
				}
			}))
			defer server.Close()
			endpoint := server.URL
			if protocol == "responses" {
				endpoint += "/responses"
			}
			runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: endpoint, Model: "local-protocol-qa"}, nil, nil, nil, nil, toolspkg.WithProcessControls(controls))
			runCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() { defer close(done); _ = runtime.Run(runCtx) }()
			defer func() { cancel(); <-done }()
			until := time.Now().Add(10 * time.Second)
			for {
				current, e := s.WorkByID(ctx, w.SessionID, w.ID)
				sqltest.Require(t, e)
				if current.State == "completed" {
					if current.Result != "process flow done" {
						t.Fatal(current.Result)
					}
					break
				}
				if time.Now().After(until) {
					t.Fatalf("not completed: %s %s", current.State, current.Result)
				}
				time.Sleep(10 * time.Millisecond)
			}
			cancel()
			<-done
			if rounds.Load() != 3 || host.counts["write"] != 1 {
				t.Fatal("duplicate dispatch", rounds.Load(), host.counts)
			}
			var callHash []byte
			var raw string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT unhex(call_sha256),reply_json FROM process_controls WHERE work_id=?1", w.ID).Scan(&callHash, &raw))
			var saved workdata.Work
			saved, e = s.WorkByID(ctx, w.SessionID, w.ID)
			sqltest.Require(t, e)
			rows, parseErr := json.Marshal(saved.Resume.Items)
			sqltest.Require(t, parseErr)
			if !strings.Contains(string(rows), "process.write") || strings.Contains(string(rows), `"name":"process_write"`) || strings.Contains(string(rows), `"name":"process__write"`) {
				t.Fatal("durable checkpoint lost canonical tool name")
			}
			if len(callHash) != 32 || !strings.Contains(raw, `"eof":true`) {
				t.Fatal("missing original receipt", raw)
			}
		})
	}
}

func TestProcessControlAliasCannotRebindReceipt(t *testing.T) {
	s, ctx := sqltest.Database(t)
	h := newControlHost()
	c, e := processrun.Open(ctx, h, s)
	sqltest.Require(t, e)
	w, o, call := controlFixture(t, s, "process.write")
	h.seed(o, "running")
	_, e = c.ControlModel(ctx, w, call)
	sqltest.Require(t, e)
	alias := call
	alias.Name = "process_write"
	cp := processCheckpoint(alias)
	raw, _ := json.Marshal(cp)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, w, raw))
	if _, e = c.ControlModel(ctx, w, alias); e == nil {
		t.Fatal("provider alias rebound a committed dotted call")
	}
	if _, found, e := s.ProcessControlReply(ctx, w, alias); e == nil || found {
		t.Fatal("foreign spelling recovered original receipt")
	}
	if h.counts["write"] != 1 {
		t.Fatal("alias caused second input")
	}
}

type controlAckLostStore struct{ *sqlite.Store }

func (s controlAckLostStore) DispatchProcessControl(ctx context.Context, w workdata.Work, call rttool.Call, run func(context.Context, processdata.ControlTicket) (string, error)) (string, error) {
	_, e := s.Store.DispatchProcessControl(ctx, w, call, run)
	if e != nil {
		return "", e
	}
	return "", fmt.Errorf("synthetic lost transaction acknowledgment")
}

func TestProcessRegistrationLostAckIsUnknown(t *testing.T) {
	s, ctx := sqltest.Database(t)
	h := newControlHost()
	c, e := processrun.Open(ctx, h, controlAckLostStore{s})
	sqltest.Require(t, e)
	w, o, call := controlFixture(t, s, "process.write")
	h.seed(o, "running")
	// Persist the exact canonical call before dispatch.
	call.Arguments = fmt.Sprintf(`{"session_id":%q,"data":"x"}`, hostport.ProcessID(o))
	raw, _ := json.Marshal(processCheckpoint(call))
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, w, raw))
	r := toolspkg.New(s, nil, nil, nil, nil, nil, toolspkg.WithProcessControls(c))
	result := sqltest.InvokeAuthorized(r, ctx, w, call, permissions.Action{})
	if result.Outcome != toolresult.ToolUnknown || h.counts["write"] != 1 {
		t.Fatal("post-dispatch error lost uncertainty", result, h.counts)
	}
	result = sqltest.InvokeAuthorized(r, ctx, w, call, permissions.Action{})
	if result.Outcome != toolresult.ToolCompleted || h.counts["write"] != 1 {
		t.Fatal("lost ack replayed input", result, h.counts)
	}
}
