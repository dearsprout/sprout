package runtimetest

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The child process speaks ACP on stdio. Its second model has a different
// effort selector. Neither discovery nor selection sends a prompt.
func runSettingsACP() {
	type obj = map[string]any
	enc := json.NewEncoder(os.Stdout)
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(nil, 4<<20)
	model := "primary"
	for scanner.Scan() {
		var q struct {
			ID     json.RawMessage
			Method string
			Params struct {
				ConfigID, Value string
				Prompt          []struct{ Text string }
			}
		}
		if json.Unmarshal(scanner.Bytes(), &q) != nil {
			return
		}
		reply := obj{"jsonrpc": "2.0", "id": q.ID}
		switch q.Method {
		case "initialize":
			reply["result"] = obj{"protocolVersion": 1, "agentInfo": obj{"version": "1.2.3"}, "agentCapabilities": obj{"mcpCapabilities": obj{"http": true}, "promptCapabilities": obj{"image": true}}}
		case "session/new", "session/set_config_option":
			if _, err := os.Stat(os.Args[0] + ".signed-out"); err == nil {
				reply["error"] = obj{"code": -32000, "message": "private@example.com"}
				break
			}
			if q.Params.ConfigID == "model" {
				model = q.Params.Value
			}
			level := "low"
			if model == "second" {
				level = "high"
			}
			reply["result"] = obj{"sessionId": "fake", "configOptions": []obj{
				{"id": "model", "currentValue": model, "options": []obj{{"value": "primary", "name": "One"}, {"value": "second", "name": "Two"}}},
				{"id": "effort", "currentValue": level, "options": []obj{{"value": level}}},
			}}
		case "session/prompt":
			answer := model
			for _, part := range q.Params.Prompt {
				if model == "primary" && strings.Contains(part.Text, "welcome") {
					answer = `{"messages":["hello"]}`
				}
				if strings.Contains(part.Text, "ask_user") {
					answer = `{"decision":"ask_user"}`
				}
			}
			_ = enc.Encode(obj{"jsonrpc": "2.0", "method": "session/update", "params": obj{"sessionId": "fake", "update": obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": answer}}}})
			reply["result"] = obj{"stopReason": "end_turn"}
		default:
			return
		}
		if enc.Encode(reply) != nil {
			return
		}
	}
}

func ACPFixture(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "fixture")
	if err := os.Symlink(binary, path); err != nil {
		t.Fatal(err)
	}
	return path
}

func Main(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "app-server" {
		runImageFixture()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--acp" {
		runSettingsACP()
		return
	}
	os.Exit(m.Run())
}
