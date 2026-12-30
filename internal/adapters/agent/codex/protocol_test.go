package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/agent/toolserver"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "app-server" {
		os.Exit(fakeServer())
	}
	os.Exit(m.Run())
}

func fakeServer() int {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 1024), maxLine)
	out := json.NewEncoder(os.Stdout)
	imageMode := slices.Contains(os.Args, "image_generation")
	searchMode := slices.Contains(os.Args, `web_search="live"`)
	var model, url, turn string
	var durable fixtureRollout
	var n int
	var resumed bool
	emit := func(method string, v object) {
		v["threadId"] = "abc"
		v["turnId"] = turn
		_ = out.Encode(object{"method": method, "params": v})
	}
	done := func(status, code string) {
		emit("turn/completed", object{"turn": object{"id": turn, "status": status, "error": object{"codexErrorInfo": code}}})
	}
	for scanner.Scan() {
		var f frame
		if json.Unmarshal(scanner.Bytes(), &f) != nil {
			return 2
		}
		var p struct {
			Model, ThreadID, ExpectedTurnID, TurnID, ApprovalPolicy, Sandbox, BaseInstructions string
			Environments                                                                       []any
			Config                                                                             struct {
				Servers map[string]struct {
					URL      string
					Token    string `json:"bearer_token_env_var"`
					Approval string `json:"default_tools_approval_mode"`
					Timeout  int    `json:"tool_timeout_sec"`
				} `json:"mcp_servers"`
			}
		}
		_ = json.Unmarshal(f.Params, &p)
		reply := func(r any) { _ = out.Encode(object{"id": f.ID, "result": r}) }
		switch f.Method {
		case "initialize":
			reply(object{"userAgent": "sprout/0.180.0"})
		case "initialized":
			continue
		case "account/read":
			home := os.Getenv("CODEX_HOME")
			mode := filepath.Base(filepath.Dir(home))
			if mode == "retry-account" {
				file := filepath.Join(home, "first-pid")
				raw, err := os.ReadFile(file)
				if os.IsNotExist(err) {
					if os.WriteFile(file, []byte(strconv.Itoa(os.Getpid())), 0600) != nil {
						return 40
					}
					_ = out.Encode(object{"id": f.ID, "error": object{"code": -32603, "message": "private-account-details", "data": object{"secret": "private-token"}}})
					continue
				}
				pid, err := strconv.Atoi(string(raw))
				if err != nil || !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
					return 41
				}
			}
			if mode == "unsigned" || searchMode && filepath.Base(filepath.Dir(filepath.Dir(home))) == "unsigned" {
				reply(object{"account": nil})
			} else {
				reply(object{"account": object{"type": "chatgpt"}})
			}
		case "modelProvider/capabilities/read":
			reply(object{"imageGeneration": filepath.Base(filepath.Dir(os.Getenv("CODEX_HOME"))) != "unsupported"})
		case "model/list":
			reply(object{"data": []any{object{"id": "test", "isDefault": true, "inputModalities": []string{"image"}, "supportedReasoningEfforts": []any{object{"reasoningEffort": "low"}}}}})
		case "account/rateLimits/read":
			reply(object{"rateLimits": object{"primary": object{"usedPercent": 42}}})
		case "thread/read", "thread/delete":
			durable.remove(out, f, p.ThreadID)
			continue
		case "thread/start", "thread/resume":
			model = p.Model
			if searchMode {
				if imageMode || f.Method != "thread/start" || len(p.Config.Servers) != 0 || len(p.Environments) != 0 || os.Getenv("SPROUT_MCP_TOKEN") != "" || !bytes.Contains(f.Params, []byte(`"ephemeral":true`)) || bytes.Contains(f.Params, []byte(`"isolatedDynamicTools":true`)) {
					return 42
				}
			}
			if imageMode {
				if model != "test" || f.Method != "thread/start" || p.ApprovalPolicy != "never" || p.Sandbox != "read-only" || p.Environments == nil || len(p.Environments) > 0 || len(p.Config.Servers) != 0 || p.BaseInstructions != "按原文调用一次生图，不改写，不提问，不输出其他内容。" || !bytes.Contains(f.Params, []byte(`"ephemeral":true`)) || os.Getenv("SPROUT_MCP_TOKEN") != "" {
					return 20
				}
				reply(object{"thread": object{"id": "abc"}, "model": model, "approvalPolicy": "never", "sandbox": object{"type": "readOnly"}})
				continue
			}
			if strings.HasPrefix(model, "durable") {
				durable.open(out, f, model, p.ThreadID, p.BaseInstructions)
				continue
			}
			resumed = f.Method == "thread/resume" && p.ThreadID == "abc"
			if p.ThreadID == "deleted" {
				_ = out.Encode(object{"id": f.ID, "error": object{"code": -32600, "message": "no rollout found for thread id deleted"}})
				continue
			}
			if p.ApprovalPolicy != "never" || p.Sandbox != "read-only" || model != "restart" && p.BaseInstructions != "system" || f.Method == "thread/start" && p.Environments == nil {
				return 3
			}
			if s, ok := p.Config.Servers["sprout"]; ok {
				url = s.URL
				if s.Token != "SPROUT_MCP_TOKEN" || s.Approval != "approve" || s.Timeout < 3600 || strings.Contains(strings.Join(os.Args, " "), url) || bytes.Contains(f.Params, []byte(os.Getenv(s.Token))) {
					return 4
				}
			}
			reply(object{"thread": object{"id": "abc"}, "model": model, "approvalPolicy": "never", "sandbox": object{"type": "readOnly"}})
			if model == "block" {
				time.Sleep(time.Minute)
			}
		case "turn/start":
			if searchMode {
				if turn != "" {
					return 43
				}
				turn = "only"
				reply(object{"turn": object{"id": turn}})
				if !fakeSearchTurn(f, emit, done) {
					return 44
				}
				continue
			}
			if imageMode {
				if turn != "" {
					return 21
				}
				turn = "only"
				reply(object{"turn": object{"id": turn}})
				if !fakeImageTurn(f, emit, done) {
					return 22
				}
				continue
			}
			if strings.HasPrefix(model, "durable") {
				durable.prompt(out, f)
				continue
			}
			n++
			turn = fmt.Sprint(n)
			reply(object{"turn": object{"id": turn}})
			emit("unknown/event", object{})
			emit("item/completed", object{"item": object{"type": "userMessage", "id": "u", "content": []any{object{"type": "text", "text": "initial"}}}})
			switch model {
			case "restart":
				if !resumed {
					req, err := http.NewRequest("POST", url, strings.NewReader(`{"id":1,"jsonrpc":"2.0","method":"tools/call","params":{"name":"sprout__set_config","arguments":{}}}`))
					if err != nil {
						return 17
					}
					req.Header.Set("Authorization", "Bearer "+os.Getenv("SPROUT_MCP_TOKEN"))
					req.Header.Set("Content-Type", "application/json")
					go func() {
						if res, err := http.DefaultClient.Do(req); err == nil {
							res.Body.Close()
						}
					}()
					continue
				}
				var receipt struct {
					Input             []any
					AdditionalContext struct{ Instructions struct{ Kind, Value string } }
					ToolOutput        struct {
						Name, Namespace, Kind string
						Output                []struct{ Text string }
					}
				}
				if json.Unmarshal(f.Params, &receipt) != nil || receipt.Input == nil || len(receipt.Input) != 0 || receipt.AdditionalContext.Instructions.Kind != "application" || !strings.Contains(receipt.AdditionalContext.Instructions.Value, "上一轮由系统暂停") || receipt.ToolOutput.Name != "sprout__set_config" || receipt.ToolOutput.Namespace != "mcp__sprout" || receipt.ToolOutput.Kind != "toolResult" || len(receipt.ToolOutput.Output) != 1 {
					return 18
				}
				emit("item/completed", object{"item": object{"type": "agentMessage", "id": "response", "text": receipt.ToolOutput.Output[0].Text}})
				done("completed", "")
				continue
			case "restored":
				expected := `"name":"sample__write"`
				if n == 2 {
					expected = `"name":"tool__call"`
				}
				if !bytes.Contains(f.Params, []byte(`"input":[]`)) || !bytes.Contains(f.Params, []byte(`"toolOutput":`)) || !bytes.Contains(f.Params, []byte(expected)) || !bytes.Contains(f.Params, []byte("VIOLET527")) || !bytes.Contains(f.Params, []byte(`"kind":"application"`)) {
					return 15
				}
			case "steer", "cancel":
				continue
			case "crash":
				return 12
			case "oversize":
				_, _ = io.CopyN(os.Stdout, strings.NewReader(strings.Repeat("x", maxLine+1)), maxLine+1)
				return 8
			case "usageLimitExceeded", "unauthorized", "contextWindowExceeded", "rateLimitExceeded", "other":
				emit("account/rateLimits/updated", object{"rateLimits": object{"primary": object{"usedPercent": 100, "resetsAt": 4102444800}}})
				done("failed", model)
				continue
			case "child":
				proc := exec.Command("/bin/sleep", "120")
				proc.Stdout = os.Stdout
				if proc.Start() != nil {
					return 5
				}
				emit("item/agentMessage/delta", object{"delta": fmt.Sprint(proc.Process.Pid)})
				continue
			case "permission":
				_ = out.Encode(object{"id": "request", "method": "item/commandExecution/requestApproval", "params": object{"threadId": "abc", "turnId": turn}})
				continue
			case "tool":
				req, _ := http.NewRequest("POST", url, strings.NewReader(`{"id":1,"jsonrpc":"2.0","method":"tools/call","params":{"name":"sample","arguments":{}}}`))
				req.Header.Set("Authorization", "Bearer "+os.Getenv("SPROUT_MCP_TOKEN"))
				req.Header.Set("Content-Type", "application/json")
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					return 6
				}
				b, _ := io.ReadAll(res.Body)
				res.Body.Close()
				if !bytes.Contains(b, []byte("receipt")) {
					return 7
				}
			}
			for _, k := range []int{10, 10, 15} {
				emit("thread/tokenUsage/updated", object{"tokenUsage": object{"total": object{"inputTokens": (n-1)*15 + k, "cachedInputTokens": n * 4, "outputTokens": n * 5, "reasoningOutputTokens": n * 2}}})
			}
		case "thread/images/read":
			if p.ThreadID != "abc" || p.TurnID != "only" || !bytes.Contains(f.Params, []byte(`"index":0`)) {
				return 23
			}
			if bytes.Contains(f.Params, []byte(`"itemId":"missing"`)) {
				reply(object{"url": "https://invalid.example/secret"})
			} else {
				reply(object{"result": imageFixture()})
			}
		case "turn/steer":
			if p.ExpectedTurnID != turn || !bytes.Contains(f.Params, []byte("extra")) {
				return 9
			}
			reply(object{"turnId": turn})
		case "turn/interrupt":
			if p.TurnID != turn {
				return 10
			}
			reply(object{})
			done("interrupted", "")
			continue
		case "":
			if !bytes.Contains(f.Result, []byte("decline")) {
				return 11
			}
		default:
			return 13
		}
		if turn == "" {
			continue
		}
		emit("item/agentMessage/delta", object{"itemId": "i", "delta": "ok"})
		for range 2 {
			emit("item/completed", object{"item": object{"type": "agentMessage", "text": "ok", "id": "i"}})
			done("completed", "")
		}
	}
	return 0
}

func fake(t *testing.T) Driver {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Driver{Home: filepath.Join(t.TempDir(), "private"), Path: path}
}

func TestOpenRetriesOpaqueAccountFailure(t *testing.T) {
	d := fake(t)
	d.Home = filepath.Join(t.TempDir(), "retry-account")
	var logs bytes.Buffer
	r := external.NewRunner(external.Deps{Name: "codex", Driver: d, Server: toolserver.Server{}, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	a := &agent.Agent{ID: "picker", Model: agent.Model{Ref: "normal"}, Prompts: []prompt.Block{{Body: "system"}}}
	got, err := r.Run(t.Context(), a, agent.RunInput{RunID: "job", Volatile: true, Input: []agent.Item{agent.Text("user", "private-input")}}, nil)
	if err != nil || got.Status != "completed" || !strings.Contains(logs.String(), "stage=account/read") || strings.Contains(logs.String(), "private-") {
		t.Fatal(err, got.Status, logs.String())
	}
}

func TestOpenRPCClassification(t *testing.T) {
	for _, tc := range []struct {
		method string
		rpc    rpcError
		want   error
	}{
		{"initialize", rpcError{Message: "connection reset by peer"}, external.Interrupted},
		{"account/read", rpcError{Code: -32603}, external.Interrupted},
		{"account/read", rpcError{Code: -32000, Message: "lookup failed"}, external.Interrupted},
		{"account/read", rpcError{Code: -32602, Message: "invalid timeout parameter"}, external.Other},
		{"account/read", rpcError{Code: -32603, Message: "401 Unauthorized"}, external.NotLoggedIn},
		{"account/read", rpcError{Code: -32603, Data: json.RawMessage(`{"codexErrorInfo":{"httpConnectionFailed":{"httpStatusCode":401}}}`)}, external.NotLoggedIn},
		{"account/read", rpcError{Code: -32603, Data: json.RawMessage(`{"codexErrorInfo":"usageLimitExceeded"}`)}, external.Quota},
		{"account/read", rpcError{Code: -32603, Message: "You've hit your usage limit"}, external.Quota},
		{"thread/start", rpcError{Message: "model does not support images"}, external.ImageUnsupported},
		{"thread/start", rpcError{Code: 400, Message: "invalid timeout parameter"}, external.Other},
		{"thread/start", rpcError{Code: 429}, external.Interrupted},
		{"thread/start", rpcError{Code: 503}, external.Interrupted},
		{"thread/start", rpcError{Code: -32603}, external.Other},
		{"thread/resume", rpcError{Message: "error sending request for url"}, external.Interrupted},
		{"thread/resume", rpcError{Message: "thread does not exist"}, external.ErrThreadMissing},
		{"turn/start", rpcError{Message: "error sending request for url"}, external.Other},
	} {
		if err := tc.rpc.classify(tc.method); !errors.Is(err, tc.want) {
			t.Errorf("%s %d: got %v, want %v", tc.method, tc.rpc.Code, err, tc.want)
		}
	}
}

type sample struct{}

func (sample) List() []external.Definition {
	return []external.Definition{{Tool: llm.Tool{Name: "sample"}}}
}
func (sample) Call(context.Context, string, json.RawMessage) (external.ToolResult, error) {
	return external.ToolResult{Text: "receipt"}, nil
}

func TestProtocol(t *testing.T) {
	for _, mode := range []string{"normal", "tool", "steer", "cancel", "crash", "oversize", "permission", "usageLimitExceeded", "unauthorized", "contextWindowExceeded", "rateLimitExceeded", "other", "child", "block"} {
		t.Run(mode, func(t *testing.T) {
			d := fake(t)
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			spec := external.ThreadSpec{Model: mode, System: "system"}
			if mode == "tool" {
				svc, err := (toolserver.Server{}).Open(ctx, sample{})
				if err != nil {
					t.Fatal(err)
				}
				defer svc.Close()
				spec.Tools = svc.Endpoint()
			}
			th, err := d.Open(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			defer th.Close()
			if mode == "block" {
				short, stop := context.WithTimeout(ctx, 150*time.Millisecond)
				defer stop()
				if _, e := th.Prompt(short, external.Input{Messages: []llm.Message{llm.Text("user", strings.Repeat("a", 1<<20))}}); e == nil || ctx.Err() != nil {
					t.Fatal("write not cancelled", e)
				}
				return
			}
			for range 2 {
				events, err := th.Prompt(ctx, external.Input{})
				if err != nil {
					t.Fatal(err)
				}
				if mode == "steer" {
					err = th.Steer(ctx, external.Input{Messages: []llm.Message{llm.Text("user", "extra")}})
				}
				if mode == "cancel" {
					err = th.Cancel(ctx)
				}
				if err != nil {
					t.Fatal(err)
				}
				var usage llm.Usage
				var kinds []external.Kind
				var failure external.Failure
				for e := range events {
					kinds = append(kinds, e.Kind)
					switch e.Kind {
					case external.Permission:
						if err = th.Answer(ctx, e.RequestID, external.Deny); err != nil {
							t.Fatal(err)
						}
					case external.TextDelta:
						if mode == "child" {
							var pid int
							if _, err = fmt.Sscan(e.Text, &pid); err != nil || pid < 2 {
								t.Fatal("invalid pid")
							}
							cancel()
							th.Close()
							for deadline := time.Now().Add(time.Second); syscall.Kill(pid, 0) == nil; {
								if time.Now().After(deadline) {
									t.Fatal("surviving process")
								}
								time.Sleep(10 * time.Millisecond)
							}
							return
						}
					case external.Usage:
						usage.Add(e.Usage)
					case external.TurnFailed:
						failure = e.Failure
						if mode == "usageLimitExceeded" && e.ResetsAt != 4102444800 {
							t.Fatal("reset lost")
						}
					}
				}
				if ctx.Err() != nil {
					t.Fatal(ctx.Err())
				}
				if mode == "crash" || mode == "oversize" {
					if len(kinds) != 0 {
						t.Fatal(kinds)
					}
					return
				}
				want := map[string]external.Failure{"cancel": external.Interrupted, "usageLimitExceeded": external.Quota, "unauthorized": external.NotLoggedIn, "contextWindowExceeded": external.ContextLimit, "rateLimitExceeded": external.Interrupted, "other": external.Other}[mode]
				if failure != want {
					t.Fatal(failure, want)
				}
				if want != "" {
					return
				}
				if !slices.Equal(kinds[max(0, len(kinds)-3):], []external.Kind{external.TextDelta, external.MessageDone, external.TurnDone}) {
					t.Fatal(kinds)
				}
				if mode != "steer" && mode != "permission" && usage != (llm.Usage{InputTokens: 15, CachedInputTokens: 4, OutputTokens: 5, ReasoningTokens: 2}) {
					t.Fatal(usage)
				}
			}
		})
	}
}

func TestResumeAndQuery(t *testing.T) {
	d := fake(t)
	ctx := t.Context()
	v, err := d.Inspect(ctx, true)
	if err != nil || !v.LoggedIn || v.Version != "0.180.0" || len(v.Models) != 1 || !v.Models[0].ImageInput || v.Limits.Primary.UsedPercent != 42 {
		t.Fatal(v, err)
	}
	spec := external.ThreadSpec{Model: "test", ThreadID: "abc", System: "system", PreviousUsage: llm.Usage{InputTokens: 10, CachedInputTokens: 4, OutputTokens: 5, ReasoningTokens: 2}}
	th, err := d.Open(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := th.Prompt(ctx, external.Input{})
	if err != nil {
		t.Fatal(err)
	}
	var u llm.Usage
	for e := range ch {
		u.Add(e.Usage)
	}
	th.Close()
	if u.InputTokens != 5 || u.OutputTokens != 0 {
		t.Fatal(u)
	}
	spec.ThreadID = "deleted"
	if _, err = d.Open(ctx, spec); !errors.Is(err, external.ErrThreadMissing) {
		t.Fatal(err)
	}
	d.Home = filepath.Join(d.Home, "unsigned")
	if _, err = d.Open(ctx, spec); !errors.Is(err, external.NotLoggedIn) {
		t.Fatal(err)
	}
	d.Path = filepath.Join(t.TempDir(), "absent")
	if _, err = d.Open(ctx, spec); !errors.Is(err, external.NotInstalled) {
		t.Fatal(err)
	}
}

func TestRestoredReceipt(t *testing.T) {
	d := fake(t)
	ctx := t.Context()
	svc, err := (toolserver.Server{}).Open(ctx, sample{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	th, err := d.Open(ctx, external.ThreadSpec{Model: "restored", System: "system", ThreadID: "abc", Tools: svc.Endpoint()})
	if err != nil {
		t.Fatal(err)
	}
	defer th.Close()
	for _, via := range []string{"", "tool.call"} {
		ch, err := th.Prompt(ctx, external.Input{ResultName: "sample.write", ResultVia: via, Instruction: "clock", Messages: []llm.Message{llm.Result("id", false, llm.Part{Type: "text", Text: "VIOLET527"}), llm.Text("user", "clock")}})
		if err != nil {
			t.Fatal(err)
		}
		var done bool
		for e := range ch {
			done = done || e.Kind == external.TurnDone
		}
		if !done {
			t.Fatal("receipt lost", via)
		}
	}
}

func TestPrivateHome(t *testing.T) {
	d := fake(t)
	user := filepath.Join(os.Getenv("HOME"), ".codex")
	if err := os.Mkdir(user, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(user, link); err != nil {
		t.Fatal(err)
	}
	if _, err := (Driver{Home: filepath.Join(link, "test")}).prepare("x"); err == nil {
		t.Fatal("accepted login directory")
	}
	if files, _ := os.ReadDir(user); len(files) != 0 {
		t.Fatal("wrote to login directory")
	}
	cwd, err := d.prepare("x")
	if err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(filepath.Join(d.Home, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		`model_provider = "sprout_openai"`,
		`image_generation = false`,
		`model_context_window = 128000`,
		`model_auto_compact_token_limit = 96000`,
		`model_auto_compact_token_limit_scope = "total"`,
		`compact_prompt = "请用简短中文`,
		`capabilities.remote_compaction = "unsupported"`,
	} {
		if !bytes.Contains(config, []byte(line)) {
			t.Errorf("missing inference setting %s", line)
		}
	}
	catalog, err := os.ReadFile(filepath.Join(d.Home, "model.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"list_mcp_resources", "list_mcp_resource_templates", "read_mcp_resource"} {
		if !bytes.Contains(catalog, []byte(`"`+name+`":{"description":"不要调用。`)) {
			t.Errorf("missing description for %s", name)
		}
	}
	for _, f := range []string{"auth.json", "auth.lock"} {
		if got, err := os.Readlink(filepath.Join(d.Home, f)); err != nil || got != filepath.Join(user, f) {
			t.Fatal("wrong login link")
		}
	}
	if err = os.WriteFile(filepath.Join(cwd, "AGENTS.md"), []byte("unexpected"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = d.prepare("x"); err == nil {
		t.Fatal("nonempty cwd")
	}
}

func TestItemShapes(t *testing.T) {
	th := thread{id: "abc"}
	seen := map[string]bool{}
	for _, v := range []struct {
		item string
		kind external.Kind
	}{
		{`{"type":"userMessage","id":"a","content":[{"type":"text","text":"test"}]}`, ""},
		{`{"type":"reasoning","id":"b","summary":["test"],"content":[]}`, external.ReasoningDone},
		{`{"type":"reasoning","id":"b","content":["test"]}`, ""},
		{`{"type":"agentMessage","id":"c","text":"test"}`, external.MessageDone},
		{`{"type":"contextCompaction","id":"d"}`, external.Compacted},
		{`{"type":"contextCompaction","id":"d"}`, ""},
	} {
		e := th.translate(frame{Method: "item/completed", Params: json.RawMessage(`{"threadId":"abc","turnId":"1","item":` + v.item + `}`)}, "1", seen)
		if e.Kind != v.kind || (e.Kind == external.ReasoningDone || e.Kind == external.MessageDone) && e.Text != "test" {
			t.Fatal(e.Kind)
		}
	}
}

func TestDeleteRefusesEscapedRollout(t *testing.T) {
	d := fake(t)
	home := d.modelHome("durable")
	outside := t.TempDir()
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, "sessions")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(outside, "rollout-test-protected.jsonl")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := d.Delete(t.Context(), "durable", "protected"); err == nil {
		t.Fatal("accepted escaped path")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "keep" {
		t.Fatal("outside file changed")
	}
}
