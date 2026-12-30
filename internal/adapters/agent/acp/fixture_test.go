package acp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "--acp" || os.Args[1] == "acp") {
		os.Exit(fake())
	}
	os.Exit(m.Run())
}

func fake() int {
	home := os.Getenv("HOME")
	mode := filepath.Base(filepath.Dir(filepath.Dir(home)))
	cwd := filepath.Join(home, "work")
	actual, _ := os.Getwd()
	canonical, _ := filepath.EvalSymlinks(cwd)
	args := os.Args[1:]
	flag := func(name string) string {
		i := slices.Index(args, name)
		if i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return "absent"
	}
	if os.Getenv("TEST_SECRET") != "" || os.Getenv("GEMINI_API_KEY") != "" || os.Getenv("QODER_PERSONAL_ACCESS_TOKEN") != "" || os.Getenv("SPROUT_HOME") != "" || os.Getenv("TMPDIR") != filepath.Join(home, "tmp") || actual != canonical || syscall.Getpgrp() != os.Getpid() {
		return 10
	}
	if args[0] == "--acp" {
		if flag("--tools") != "" || flag("--setting-sources") != "" || flag("--config-dir") != filepath.Join(home, ".qoder") || !slices.Contains(args, "--strict-mcp-config") || flag("--permission-mode") != "default" {
			return 11
		}
		if mode == "stream" && flag("--system-prompt") != "prefix" {
			return 12
		}
	}
	if args[0] == "acp" {
		if flag("--agent") != "sprout" || flag("--gemini-dir") != ".gemini" || flag("--app-data-dir") != "antigravity-cli" || !slices.Contains(args, "--include-default-customizations=false") || !slices.Contains(args, "--sandbox") || !slices.Contains(args, "--disable-telemetry") {
			return 31
		}
		if dst, err := os.Readlink(filepath.Join(home, "Library/Keychains")); err != nil || strings.HasPrefix(dst, home) {
			return 34
		}
		b, err := os.ReadFile(filepath.Join(home, ".gemini/config/agents/sprout.md"))
		if err != nil || !strings.Contains(string(b), "excludeDefaultComponents: true") || !strings.Contains(string(b), "tools: []") {
			return 32
		}
		b, err = os.ReadFile(filepath.Join(home, ".gemini/antigravity-cli/settings.json"))
		if err != nil || !strings.Contains(string(b), "read_url(*)") || !strings.Contains(string(b), "command(*)") {
			return 33
		}
	}
	scan := bufio.NewScanner(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	const sid = "remote-1"
	var server struct {
		URL, Type, Name         string
		Headers                 []struct{ Name, Value string }
		Timeout, TimeoutSeconds int
	}
	var promptID json.RawMessage
	resumed := false
	model, level := "primary", "medium"
	config := func() object {
		return object{"configOptions": []object{
			{"type": "boolean", "id": "other", "currentValue": false},
			{"category": "model", "id": "model", "currentValue": model, "options": []object{{"value": "primary", "name": "One"}, {"value": "second", "name": "Two"}}},
			{"category": "thought_level", "id": "effort", "currentValue": level, "options": []object{{"value": "low"}, {"value": "medium"}}},
		}}
	}
	send := func(v object) { v["jsonrpc"] = "2.0"; _ = out.Encode(v) }
	update := func(id, kind, body string) {
		send(object{"method": "session/update", "params": object{"sessionId": id, "update": object{"sessionUpdate": kind, "content": object{"type": "text", "text": body}}}})
	}
	for scan.Scan() {
		var f frame
		if json.Unmarshal(scan.Bytes(), &f) != nil || f.JSONRPC != "2.0" {
			return 13
		}
		var p struct {
			ProtocolVersion                 int
			ClientCapabilities              object
			Cwd, SessionID, ConfigID, Value string
			MCPServers                      []json.RawMessage
			Prompt                          []object
		}
		_ = json.Unmarshal(f.Params, &p)
		reply := func(result object) { send(object{"id": f.ID, "result": result}) }
		fail := func(code int, reason string) {
			send(object{"id": f.ID, "error": object{"code": code, "message": "429 quota exceeded do not echo " + os.Getenv("HOME"), "data": object{"reason": reason, "resetsAt": 1770000000}}})
		}
		switch f.Method {
		case "initialize":
			if p.ProtocolVersion != 1 || p.ClientCapabilities == nil || len(p.ClientCapabilities) > 0 {
				return 14
			}
			caps := object{"resume": object{}}
			if mode == "load" {
				delete(caps, "resume")
			}
			send(object{"id": 999, "result": object{}})
			reply(object{"agentInfo": object{"version": "1.0"}, "protocolVersion": 1, "agentCapabilities": object{"loadSession": true, "sessionCapabilities": caps, "mcpCapabilities": object{"http": mode != "nohttp"}, "promptCapabilities": object{"image": true}}})
		case "session/new", "session/resume", "session/load":
			if args[0] == "acp" {
				b, _ := os.ReadFile(filepath.Join(home, ".gemini/config/agents/sprout.md"))
				if strings.Contains(string(b), "inheritMcp: true") != (len(p.MCPServers) > 0) {
					return 34
				}
			}
			if mode == "unsigned" {
				fail(-32000, "")
				continue
			}
			if mode == "open-unavailable" {
				fail(-32603, "UNAVAILABLE")
				continue
			}
			if mode == "structured" && len(p.MCPServers) > 0 {
				return 36
			}
			if p.Cwd != cwd || p.MCPServers == nil || len(p.MCPServers) > 1 {
				return 15
			}
			if len(p.MCPServers) > 0 {
				wantTimeout := 0
				if args[0] == "--acp" {
					wantTimeout = 86400000
				}
				if json.Unmarshal(p.MCPServers[0], &server) != nil || server.Type != "http" || server.Name != "sprout" || len(server.Headers) != 1 || server.Headers[0].Name != "Authorization" || !strings.HasPrefix(server.Headers[0].Value, "Bearer ") || server.Timeout != wantTimeout || server.TimeoutSeconds != 0 {
					return 16
				}
				if strings.Contains(strings.Join(os.Args, " "), strings.TrimPrefix(server.Headers[0].Value, "Bearer ")) {
					return 17
				}
			}
			result := config()
			if f.Method != "session/new" {
				if p.SessionID != sid || (mode == "load") != (f.Method == "session/load") {
					return 18
				}
				if mode == "missing" {
					fail(-32002, "")
					continue
				}
				resumed = true
				update(sid, "agent_message_chunk", "replayed")
			} else {
				result["sessionId"] = sid
			}
			reply(result)
		case "session/set_config_option":
			if p.SessionID != sid {
				return 19
			}
			switch p.ConfigID {
			case "model":
				model = p.Value
			case "effort":
				level = p.Value
			default:
				return 20
			}
			reply(config())
		case "session/cancel":
			if p.SessionID != sid {
				return 21
			}
			send(object{"id": promptID, "result": object{"stopReason": "cancelled"}})
		case "session/prompt":
			if p.SessionID != sid || len(p.Prompt) == 0 {
				return 22
			}
			promptID = f.ID
			switch mode {
			case "redact":
				if len(server.Headers) == 0 {
					return 37
				}
				fmt.Fprintln(os.Stderr, server.Headers[0].Value)
				send(object{"id": f.ID, "error": object{"code": -32603, "message": server.Headers[0].Value, "data": server.Headers[0].Value}})
				continue
			case "stream":
				if model != "second" || level != "low" || len(p.Prompt) != 3 || !strings.HasSuffix(p.Prompt[2]["text"].(string), "clock") || !strings.Contains(p.Prompt[1]["text"].(string), "JSON Schema") {
					return 23
				}
				update(sid, "agent_thought_chunk", "private")
				update("other", "agent_message_chunk", "wrong")
				update(sid, "agent_message_chunk", "one")
				send(object{"id": 999, "result": object{"stopReason": "cancelled"}})
				update(sid, "agent_message_chunk", "two")
				reply(object{"stopReason": "end_turn", "usage": object{"inputTokens": 13, "outputTokens": 3, "cachedReadTokens": 8}})
				continue
			case "native", "mcp", "foreign", "changed", "orphan", "buffered":
				call := object{"sessionUpdate": "tool_call", "toolCallId": "t", "name": "call_mcp_tool", "title": "MCP Tool probe__read",
					"args": object{"ServerName": "sprout", "ToolName": "probe__read"}, "rawInput": object{"ServerName": "sprout", "ToolName": "probe__read"}}
				notify := func(u object) {
					send(object{"method": "session/update", "params": object{"sessionId": sid, "update": u}})
				}
				switch mode {
				case "buffered":
					for range 16 {
						update(sid, "agent_message_chunk", "before")
					}
					call["name"] = "search_web"
				case "native":
					call["name"] = "run_command"
				case "foreign":
					call["args"] = object{"ServerName": "other", "ToolName": "probe__read"}
				case "orphan":
					call["sessionUpdate"] = "tool_call_update"
				}
				notify(call)
				if mode == "changed" {
					notify(object{"sessionUpdate": "tool_call_update", "toolCallId": "t", "name": "schedule"})
				} else {
					notify(object{"sessionUpdate": "tool_call_update", "toolCallId": "t", "status": "completed"})
				}
				update(sid, "agent_message_chunk", "ok")
				reply(object{"stopReason": "end_turn", "usage": object{"inputTokens": 7968, "outputTokens": 106, "cachedReadTokens": 3434, "thoughtTokens": 65, "totalTokens": 11508}})
				continue
			case "boundary":
				call := func(id string) {
					send(object{"method": "session/update", "params": object{"sessionId": sid, "update": object{"sessionUpdate": "tool_call", "toolCallId": id}}})
				}
				update(sid, "agent_message_chunk", "before")
				call("1")
				call("2")
				update(sid, "agent_message_chunk", "after")
				reply(object{"stopReason": "end_turn"})
				continue
			case "structured":
				if len(p.MCPServers) > 0 || !strings.Contains(string(f.Params), "JSON Schema") {
					return 35
				}
				if strings.Contains(string(f.Params), "invalid structured output") {
					update(sid, "agent_message_chunk", `{"decision":"deny"}`)
				} else {
					update(sid, "agent_message_chunk", "invalid")
				}
			case "permission":
				for _, pair := range []struct {
					id   any
					want string
				}{{42, "yes"}, {"abc", "no"}} {
					if args[0] == "acp" {
						pair.want = "no"
					}
					send(object{"id": pair.id, "method": "session/request_permission", "params": object{"sessionId": sid, "toolCall": object{"toolCallId": "call", "kind": "execute", "title": "write", "rawInput": object{"command": "example"}}, "options": []object{{"kind": "allow_always", "optionId": "never"}, {"kind": "allow_once", "optionId": "yes"}, {"kind": "reject_once", "optionId": "no"}}}})
					var answer struct {
						ID     any
						Result struct {
							Outcome struct{ Outcome, OptionID string }
						}
					}
					if !scan.Scan() || json.Unmarshal(scan.Bytes(), &answer) != nil || fmt.Sprint(answer.ID) != fmt.Sprint(pair.id) || answer.Result.Outcome.Outcome != "selected" || answer.Result.Outcome.OptionID != pair.want {
						return 24
					}
				}
			case "approval":
				if !resumed {
					send(object{"method": "session/update", "params": object{"sessionId": sid, "update": object{"sessionUpdate": "tool_call", "toolCallId": "1", "name": "call_mcp_tool", "args": object{"ServerName": "sprout", "ToolName": "sprout__set_config"}, "content": []object{{"type": "content"}}}}})
					if len(server.Headers) == 0 {
						return 25
					}
					go func() {
						req, err := http.NewRequest("POST", server.URL, strings.NewReader(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"sprout__set_config","arguments":{}}}`))
						if err != nil {
							return
						}
						req.Header.Set("Content-Type", "application/json")
						req.Header.Set("Authorization", server.Headers[0].Value)
						if resp, e := http.DefaultClient.Do(req); e == nil {
							io.Copy(io.Discard, resp.Body)
							resp.Body.Close()
						}
					}()
					continue
				}
				if !strings.Contains(string(f.Params), "上一轮由系统暂停") || !strings.Contains(string(f.Params), "VIOLET527") || !strings.Contains(string(f.Params), "sprout.set_config") {
					return 26
				}
				update(sid, "agent_message_chunk", "VIOLET527")
			case "cancel":
				continue
			case "crash":
				child := exec.Command("/bin/sleep", "60")
				child.Stdout = os.Stdout
				if child.Start() != nil {
					return 27
				}
				_ = os.WriteFile(filepath.Join(home, "pid"), []byte(fmt.Sprint(child.Process.Pid)), 0600)
				return 28
			case "oversize":
				_, _ = io.WriteString(os.Stdout, strings.Repeat("z", 33<<20))
				return 29
			case "quota":
				fail(-32603, "QUOTA_EXHAUSTED")
				continue
			case "rate":
				fail(-32603, "RESOURCE_EXHAUSTED")
				continue
			case "limit":
				fail(-32603, "CONTEXT_LENGTH_EXCEEDED")
				continue
			default:
				update(sid, "agent_message_chunk", "ok")
			}
			reply(object{"stopReason": "end_turn"})
		default:
			return 30
		}
	}
	return 0
}
