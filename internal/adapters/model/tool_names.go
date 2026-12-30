package model

import (
	"encoding/json"
	"fmt"
	"strings"

	model "github.com/dearsprout/sprout/internal/runtime/llm"
)

func toolWireName(name string) (string, error) {
	wire := strings.ReplaceAll(name, ".", "__")
	if len(wire) > 64 {
		return "", fmt.Errorf("tool wire name exceeds provider limit: %s", name)
	}
	return wire, nil
}

// Wire encoding is confined to the provider boundary. Runtime calls, receipts,
// approvals, prompts and recovery data retain the canonical tool identifier.
func encodeToolNames(request model.Request) (model.Request, func(*model.Message) error, error) {
	// Only current declarations own wire names. History can include guesses
	// made before a namespace was loaded, including the wire spelling itself.
	decode, aliases := map[string]string{}, map[string]string{}
	request.Tools = append([]model.Tool(nil), request.Tools...)
	for i, tool := range request.Tools {
		wire, err := toolWireName(tool.Name)
		if err != nil {
			return request, nil, err
		}
		if old, ok := decode[wire]; ok && old != tool.Name {
			return request, nil, fmt.Errorf("tool wire name collision: %s and %s", old, tool.Name)
		}
		decode[wire] = tool.Name
		request.Tools[i].Name = wire
		if tool.Name != wire {
			aliases[tool.Name] = wire
		}
	}
	if len(aliases) > 0 {
		raw, _ := json.Marshal(aliases)
		request.System += "\nProvider function-name encoding (canonical name -> function name). When calling a function, use its declared encoded name; semantics and permissions are unchanged:\n" + string(raw)
	}
	if name := request.ToolChoice.Name; name != "" {
		if wire, ok := aliases[name]; ok {
			request.ToolChoice.Name = wire
		} else if decode[name] != name {
			return request, nil, fmt.Errorf("forced tool is undeclared")
		}
	}
	request.Messages = append([]model.Message(nil), request.Messages...)
	for i := range request.Messages {
		m := &request.Messages[i]
		m.Parts = append([]model.Part(nil), m.Parts...)
		for j, p := range m.Parts {
			if p.ToolCall != nil {
				c := *p.ToolCall
				wire, err := toolWireName(c.Name)
				if err != nil {
					return request, nil, err
				}
				c.Name = wire
				m.Parts[j].ToolCall = &c
			}
		}
	}
	restore := func(m *model.Message) error {
		for _, p := range m.Parts {
			if c := p.ToolCall; c != nil {
				if name, ok := decode[c.Name]; ok {
					c.Name = name
				} else if strings.Contains(c.Name, "__") && !strings.Contains(c.Name, ".") {
					// External identifiers can contain literal "__". Without a
					// declaration the reverse mapping is only a diagnostic hint.
					c.Name = strings.ReplaceAll(c.Name, "__", ".")
					c.NameInferred = true
				}
			}
		}
		return nil
	}
	return request, restore, nil
}
