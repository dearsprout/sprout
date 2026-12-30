package acp

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/agent/toolserver"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func TestAntigravityPrivateCatalogAndHook(t *testing.T) {
	user, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", user)
	must(t, os.Mkdir(filepath.Join(user, ".gemini"), 0700))
	must(t, os.WriteFile(filepath.Join(user, ".gemini/GEMINI.md"), []byte("UNRELATED_RULE"), 0600))
	srv, err := (toolserver.Server{}).Open(t.Context(), new(sample))
	must(t, err)
	defer srv.Close()
	ep := srv.Endpoint()
	base := ep.List
	ep.List = func() []external.Definition {
		return append(base(), external.Definition{Tool: llm.Tool{Name: "tool.call", Parameters: json.RawMessage(`{"type":"object"}`)}})
	}
	for _, enabled := range []bool{true, false} {
		spec := external.ThreadSpec{System: "FIXED"}
		if enabled {
			spec.Tools = ep
		}
		_, err = antigravity(home, spec)
		must(t, err)
		config := filepath.Join(home, ".gemini/config")
		agent, err := os.ReadFile(filepath.Join(config, "agents/sprout.md"))
		must(t, err)
		body := string(agent)
		if !strings.Contains(body, "---\nFIXED") || strings.Contains(body, "UNRELATED_RULE") || strings.Contains(body, ep.URL) || strings.Contains(body, ep.Token) {
			t.Fatal("private instructions or endpoint leaked")
		}
		if _, err = os.Lstat(filepath.Join(home, ".gemini/GEMINI.md")); !os.IsNotExist(err) {
			t.Fatal("inherited user rules")
		}
		for _, item := range []string{`"name":"probe.read"`, `"ToolName":"probe__read"`, `"ToolName":"tool__call"`, `"ServerName":"sprout"`, `"ArgumentsSchema":{`, `"call_mcp_tool"`} {
			if strings.Contains(body, item) != enabled {
				t.Fatal("incorrect MCP catalog", item)
			}
		}
		var hooks struct {
			Sprout struct {
				PreToolUse []struct {
					Matcher string
					Hooks   []struct{ Command string }
				}
			}
		}
		raw, err := os.ReadFile(filepath.Join(config, "hooks.json"))
		must(t, err)
		must(t, json.Unmarshal(raw, &hooks))
		guard := hooks.Sprout.PreToolUse[0]
		if guard.Matcher != ".*" {
			t.Fatal("hook must cover unknown tool names")
		}
		check := func(input, want string) {
			t.Helper()
			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", guard.Hooks[0].Command)
			cmd.Stdin = strings.NewReader(input)
			result, err := cmd.Output()
			must(t, err)
			if strings.TrimSpace(string(result)) != `{"decision":"`+want+`"}` {
				t.Fatal("incorrect hook decision", input)
			}
		}
		for _, name := range []string{"run_command", "read_file", "write_file", "search_web", "read_url_content", "schedule", "invoke_subagent", "manage_subagents", "ask_question", "future_tool"} {
			check(`{"toolCall":{"name":"`+name+`","args":{"ServerName":"sprout","ToolName":"probe__read"}}}`, "deny")
		}
		check(`{"toolCall":{"name":"call_mcp_tool","args":{"ServerName":"other","ToolName":"probe__read"}}}`, "deny")
		check(`{"toolCall":`, "deny")
		want := "deny"
		if _, err := os.Stat("/usr/bin/jq"); enabled && err == nil {
			want = "allow"
		}
		check(`{"toolCall":{"name":"call_mcp_tool","args":{"ServerName":"sprout","ToolName":"probe__read"}}}`, want)
	}
}

func TestAntigravityForwardedCall(t *testing.T) {
	raw := json.RawMessage(`{"ServerName":"sprout","ToolName":"tool__call","Arguments":{"name":"probe.read","arguments":{}}}`)
	calls := map[string]string{}
	start := sessionUpdate{SessionUpdate: "tool_call", ToolCallID: "1", Name: "call_mcp_tool", Args: raw}
	update := sessionUpdate{SessionUpdate: "tool_call_update", ToolCallID: "1", RawInput: raw}
	if !sproutCall(calls, start) || !sproutCall(calls, update) {
		t.Fatal("valid forwarded call rejected")
	}
	update.RawInput = json.RawMessage(`{"ServerName":"sprout","ToolName":"probe__read"}`)
	if sproutCall(calls, update) {
		t.Fatal("changed transport name accepted")
	}
}

func TestAntigravityFailureSurvivesFullStream(t *testing.T) {
	d := fixture(t, "buffered")
	d.Profile = Antigravity
	th := open(t, d, external.ThreadSpec{Model: "primary"})
	events, err := th.Prompt(t.Context(), external.Input{})
	must(t, err)
	// A slow consumer must still see the terminal failure after the CLI
	// has been stopped. EOF alone would signal a retryable interruption.
	select {
	case <-th.(*thread).Done:
		time.Sleep(50 * time.Millisecond) // Leave the queue full while the driver reports failure.
	case <-time.After(5 * time.Second):
		t.Fatal("unexpected tool did not stop the CLI")
	}
	var last external.Event
	for e := range events {
		last = e
	}
	if last.Kind != external.TurnFailed || last.Failure != external.Other {
		t.Fatal("missing terminal failure", last.Kind)
	}
}

func TestAntigravityToolEvents(t *testing.T) {
	for _, mode := range []string{"native", "foreign", "changed", "orphan", "boundary", "unregistered", "mcp", "permission"} {
		t.Run(mode, func(t *testing.T) {
			actual := mode
			spec := external.ThreadSpec{Model: "primary", Tools: external.Endpoint{URL: "http://127.0.0.1:1/mcp", Token: "synthetic"}}
			if mode == "unregistered" {
				actual = "mcp"
				spec.Tools = external.Endpoint{}
			}
			d := fixture(t, actual)
			d.Profile = Antigravity
			th := open(t, d, spec)
			events := turn(t, th, external.Input{})
			switch mode {
			case "mcp":
				want := llm.Usage{InputTokens: 11402, CachedInputTokens: 3434, OutputTokens: 106, ReasoningTokens: 65}
				if len(events) != 4 || events[0].Text != "ok" || events[1].Kind != external.Usage || events[1].Usage != want || events[3].Kind != external.TurnDone {
					t.Fatal(events)
				}
			case "permission":
				if len(events) != 1 || events[0].Kind != external.TurnDone {
					t.Fatal("native permission was not denied by driver", events)
				}
			default:
				if events[len(events)-1].Kind != external.TurnFailed || events[len(events)-1].Failure != external.Other {
					t.Fatal("unexpected tool did not stop the turn", events)
				}
				select {
				case <-th.(*thread).Done:
				default:
					t.Fatal("CLI still running after unexpected tool")
				}
			}
		})
	}
}
