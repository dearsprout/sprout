package sqlitetest

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/features/tool/discovery"
)

// Product fixtures inspect canonical calls; adapter tests separately assert the
// real wire spelling, round-trip recovery and collision rejection.
func DecodeModelFixture(reader io.Reader, output any) error {
	var data any
	if err := json.NewDecoder(reader).Decode(&data); err != nil {
		return err
	}
	var visit func(any)
	visit = func(value any) {
		switch v := value.(type) {
		case map[string]any:
			for key, item := range v {
				if text, ok := item.(string); ok {
					if key == "name" {
						v[key] = strings.ReplaceAll(text, "__", ".")
					}
					if key == "instructions" || key == "content" {
						v[key] = strings.Split(text, "\nProvider function-name encoding (")[0]
					}
				} else {
					visit(item)
				}
			}
		case []any:
			for _, item := range v {
				visit(item)
			}
		}
	}
	if root, ok := data.(map[string]any); ok {
		if _, model := root["model"]; model {
			visit(root)
			// Product fixtures address the last conversation message. The
			// runtime appends its own clock after the history cache boundary.
			if messages, ok := root["messages"].([]any); ok && len(messages) > 1 {
				tail, _ := messages[len(messages)-1].(map[string]any)
				if tail["role"] == "user" && tail["content"] == "用户时区未知" {
					root["messages"] = messages[:len(messages)-1]
				}
			}
		}
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, output)
}

// Fixture models discover the real namespace schema before executing a product tool.
func WriteNamespaceLoad(t *testing.T, w http.ResponseWriter, available []string, id string, paths ...string) {
	t.Helper()
	found := false
	for _, name := range available {
		if name == discovery.LoadToolNamespace {
			found = true
		}
	}
	if !found {
		t.Errorf("namespace loader absent: %v", available)
		http.Error(w, "loader absent", 500)
		return
	}
	args, err := json.Marshal(map[string]any{"paths": paths})
	Require(t, err)
	WriteToolCall(w, id, discovery.LoadToolNamespace, string(args))
}

func WriteToolCall(w http.ResponseWriter, id, name, args string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": id, "type": "function", "function": map[string]string{"name": name, "arguments": args}}}}}}})
}
