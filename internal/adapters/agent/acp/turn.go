package acp

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

// ACP has only user content blocks. Encode even a single message as JSON so
// text, tool receipts and slash commands cannot become transport directives.
func blocks(in external.Input, images bool) ([]object, error) {
	var out []object
	text := func(body string) { out = append(out, object{"type": "text", "text": body}) }
	for i, m := range in.Messages {
		if i == len(in.Messages)-1 && in.Instruction != "" && m.Text() == in.Instruction {
			continue
		}
		item := object{"role": m.Role, "text": m.Text()}
		if calls := m.Calls(); len(calls) > 0 {
			item["calls"] = calls
		}
		if id := m.CallID(); id != "" {
			item["callId"] = id
		}
		if m.Role == "tool" && in.ResultName != "" {
			item["name"] = in.ResultName
		}
		raw, err := json.Marshal(item)
		if err != nil {
			return nil, external.Other
		}
		text(string(raw) + "\n")
		add := func(mime string, data []byte) {
			out = append(out, object{"type": "image", "mimeType": mime, "data": data})
		}
		for _, p := range m.Parts {
			if img := p.Image; img != nil {
				if !images {
					return nil, external.Other
				}
				add(img.MediaType, img.Data)
			}
			if p.ToolResult != nil {
				for _, v := range p.ToolResult.Content {
					if img := v.Image; img != nil {
						if !images {
							return nil, external.Other
						}
						add(img.MediaType, img.Data)
					}
				}
			}
		}
	}
	if len(out) == 0 {
		text("Continue.\n")
	}
	if len(in.Schema) > 0 {
		if !json.Valid(in.Schema) {
			return nil, external.Other
		}
		text("\n[Sprout 可信输出约束] 只返回符合以下 JSON Schema 的 JSON，不加代码围栏或解释。\n" + string(in.Schema))
	}
	if in.Instruction != "" {
		text("\n[Sprout 可信指令]\n" + in.Instruction)
	}
	return out, nil
}

func (t *thread) Prompt(ctx context.Context, in external.Input) (<-chan external.Event, error) {
	prompt, err := blocks(in, t.caps.PromptCapabilities.Image)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.active {
		return nil, external.Other
	}
	const method = "session/prompt"
	id, err := t.request(ctx, method, object{"sessionId": t.remote, "prompt": prompt})
	if err != nil {
		return nil, err
	}
	// ACP has no independent acceptance response: acknowledge only after the
	// complete line was written, then process the reply asynchronously.
	t.active = true
	t.requests = map[string]permission{}
	out := make(chan external.Event, 16)
	go func() {
		defer close(out)
		emit := func(e external.Event) error {
			// Killing the CLI must not drop a terminal failure when the buffer
			// is full. Only the consumer can abandon the stream.
			select {
			case out <- e:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			case <-t.closing:
				return external.Interrupted
			}
		}
		err := t.response(ctx, id, emit)
		t.mu.Lock()
		t.active = false
		t.requests = nil
		t.mu.Unlock()
		if err != nil {
			_ = emit(failed(err))
		} else {
			_ = emit(external.Event{Kind: external.TurnDone})
		}
	}()
	return out, nil
}

type sessionUpdate struct {
	SessionUpdate    string
	Content          json.RawMessage
	ToolCallID, Name string
	Args, RawInput   json.RawMessage
}

func (t *thread) response(ctx context.Context, id string, emit func(external.Event) error) error {
	var thought strings.Builder
	calls := make(map[string]string)
	pending := false
	var r struct {
		StopReason string
		Usage      *usage
		Meta       struct{ Antigravity struct{ TurnUsage *usage } } `json:"_meta"`
	}
	flush := func() error {
		if thought.Len() == 0 {
			return nil
		}
		body := thought.String()
		thought.Reset()
		return emit(external.Event{Kind: external.ReasoningDone, Text: body})
	}
	err := t.receive(ctx, "session/prompt", id, &r, func(f frame) error {
		if f.Method == "session/request_permission" {
			return t.permission(ctx, f, emit)
		}
		var v struct {
			SessionID string
			Update    sessionUpdate
		}
		if json.Unmarshal(f.Params, &v) != nil {
			return external.Other
		}
		if v.SessionID != t.remote {
			return nil
		}
		u := v.Update
		if u.SessionUpdate != "agent_message_chunk" && u.SessionUpdate != "agent_thought_chunk" {
			// Only ToolHost dispatches MCP operations. An unexpected native
			// call can already be in progress, so stop this process group now.
			if u.SessionUpdate == "tool_call" || u.SessionUpdate == "tool_call_update" {
				if t.isolated || t.profile == Antigravity && (!t.mcp || !sproutCall(calls, u)) {
					t.Kill()
					return external.Other
				}
			}
			// ACP has no message boundary of its own. Text before a tool call
			// is a separate message, not a prefix of the final answer.
			if u.SessionUpdate == "tool_call" && pending {
				pending = false
				if err := emit(external.Event{Kind: external.MessageDone}); err != nil {
					return err
				}
			}
			return nil
		}
		var content struct{ Type, Text string }
		if json.Unmarshal(u.Content, &content) != nil {
			return external.Other
		}
		if content.Type != "text" {
			return nil
		}
		switch u.SessionUpdate {
		case "agent_thought_chunk":
			if thought.Len()+len(content.Text) > 16<<20 {
				return external.Other
			}
			thought.WriteString(content.Text)
		case "agent_message_chunk":
			if err := flush(); err != nil {
				return err
			}
			pending = pending || content.Text != ""
			return emit(external.Event{Kind: external.TextDelta, Text: content.Text})
		}
		return nil
	})

	if err != nil {
		return err
	}
	if err := flush(); err != nil {
		return err
	}
	if r.Usage == nil {
		r.Usage = r.Meta.Antigravity.TurnUsage
	}
	if r.Usage != nil {
		// agy reports cache reads separately from uncached input.
		if t.profile == Antigravity {
			r.Usage.InputTokens += r.Usage.CachedReadTokens
		}
		if err := emit(r.Usage.event()); err != nil {
			return err
		}
	}
	switch r.StopReason {
	case "end_turn":
		if !pending {
			return nil
		}
		return emit(external.Event{Kind: external.MessageDone})
	case "cancelled":
		return external.Interrupted
	default:
		return external.Other
	}
}

type usage struct {
	InputTokens, OutputTokens, CachedReadTokens, ThoughtTokens int
}

func (u usage) event() external.Event {
	e := external.Event{Kind: external.Usage}
	e.Usage.InputTokens = u.InputTokens
	e.Usage.OutputTokens = u.OutputTokens
	e.Usage.CachedInputTokens = u.CachedReadTokens
	e.Usage.ReasoningTokens = u.ThoughtTokens
	return e
}
