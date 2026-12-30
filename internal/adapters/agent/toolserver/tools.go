package toolserver

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

// Some clients normalize punctuation before offering tools to a model.
// Keep the familiar double underscore for dots. Escape ambiguous names into
// a disjoint namespace and reverse only through the active declarations.
func wire(name string) string {
	v := strings.ReplaceAll(name, ".", "__")
	if strings.Contains(name, "__") || strings.Contains(name, "_.") || strings.Contains(name, "._") || strings.HasPrefix(v, "mcp_") || len(v) > 64 ||
		strings.IndexFunc(v, func(c rune) bool {
			return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_')
		}) >= 0 {
		digest := sha256.Sum256([]byte(name))
		return fmt.Sprintf("mcp_%x", digest[:30])
	}
	return v
}

func list(defs []external.Definition) []object {
	out := make([]object, 0, len(defs))
	for _, d := range defs {
		out = append(out, object{"name": wire(d.Name), "description": d.Description, "inputSchema": d.Parameters,
			"annotations": object{"readOnlyHint": d.ReadOnly, "destructiveHint": d.Destructive, "idempotentHint": d.Idempotent, "openWorldHint": d.OpenWorld}})
	}
	return out
}

type entry struct {
	digest  [32]byte
	done    chan struct{}
	result  object
	invalid bool
}

// A run has one authenticated MCP peer. A disconnected POST must not cancel
// an admitted effect or make its retransmission execute a second time.
func (s *service) call(req request) (object, bool) {
	var p struct {
		Name      string
		Arguments json.RawMessage
	}
	if json.Unmarshal(req.Params, &p) != nil || p.Name == "" {
		return nil, true
	}
	if len(p.Arguments) == 0 {
		p.Arguments = json.RawMessage("{}")
	}
	if p.Arguments[0] != '{' {
		return nil, true
	}
	key := string(req.ID)
	if req.ID[0] == '"' {
		var id string
		_ = json.Unmarshal(req.ID, &id)
		key = "s" + id
	}
	digest := sha256.Sum256(req.Params)
	s.mu.Lock()
	if old := s.calls[key]; old != nil {
		s.mu.Unlock()
		if old.digest != digest {
			return nil, true
		}
		<-old.done
		return old.result, old.invalid
	}
	if len(s.calls) >= 4096 || len(key) > 512 {
		s.mu.Unlock()
		return nil, true
	}
	c := &entry{digest: digest, done: make(chan struct{})}
	s.calls[key] = c
	s.mu.Unlock()
	defer close(c.done)
	for _, d := range s.host.List() {
		if wire(d.Name) != p.Name {
			continue
		}
		v, err := s.host.Call(s.ctx, d.Name, p.Arguments)
		if err != nil {
			v = external.ToolResult{Text: "tool unavailable", IsError: true}
		}
		content := []object{{"type": "text", "text": v.Text}}
		for _, img := range v.Images {
			content = append(content, object{"type": "image", "mimeType": img.MediaType, "data": img.Data})
		}
		c.result = object{"content": content, "isError": v.IsError}
		return c.result, false
	}
	c.invalid = true
	return nil, true
}

// A model may look for tools among the resources. An empty list would leave it
// retrying, so the only entry says how tools are reached.
func guide(defs []external.Definition) object {
	text := "这里没有工具。Sprout 的工具已在你的工具列表中，名称以 mcp__sprout__ 开头，请直接调用。"
	if slices.ContainsFunc(defs, func(d external.Definition) bool { return d.Name == "tool.load" }) {
		text += "需要其他工具时，先调用 mcp__sprout__tool__load，参数为 {\"paths\":[\"分组名\"]}；再调用 mcp__sprout__tool__call，参数为 {\"name\":\"分组名.工具名\",\"arguments\":{}}。现在就按这两步继续，不要再查询资源。"
	}
	return object{"uri": "sprout://tools", "name": "如何使用 Sprout 工具", "description": text, "mimeType": "text/plain"}
}
