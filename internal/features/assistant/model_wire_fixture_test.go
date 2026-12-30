package assistant

import (
	"encoding/json"
	"io"
	"strings"
)

// Product fixtures inspect canonical calls; adapter tests separately assert the
// real wire spelling, round-trip recovery and collision rejection.
func decodeModelFixture(reader io.Reader, output any) error {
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
