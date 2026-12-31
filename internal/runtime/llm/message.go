package llm

import (
	"encoding/json"
	"strings"
)

const (
	MissingToolName   ProtocolErrorKind = "missing_tool_name"
	MissingCallID     ProtocolErrorKind = "missing_call_id"
	DuplicateCallID   ProtocolErrorKind = "duplicate_call_id"
	IncompleteStream  ProtocolErrorKind = "incomplete_stream"
	MalformedResponse ProtocolErrorKind = "malformed_response"
	TruncatedToolCall ProtocolErrorKind = "truncated_tool_call"
	ThinkingOnly      ProtocolErrorKind = "thinking_only"
	TextDelta         StreamEventKind   = "text_delta"
	ItemCompleted     StreamEventKind   = "item_completed"
	ToolCallStarted   StreamEventKind   = "tool_call_started"
)

func (s StreamSink) Send(e StreamEvent) error {
	if s != nil {
		return s(e)
	}
	return nil
}
func (t ThinkingMode) Valid() bool {
	return t == "" || t == ThinkingDefault || t == ThinkingEnabled || t == ThinkingLow || t == ThinkingDisabled
}
func Text(role Role, text string) Message {
	return Message{Role: role, Parts: []Part{{Type: "text", Text: text}}}
}
func (m Message) Text() string {
	var b strings.Builder
	for _, p := range m.Parts {
		if p.Type == "text" {
			b.WriteString(p.Text)
		}
		if p.ToolResult != nil {
			for _, c := range p.ToolResult.Content {
				if c.Type == "text" {
					b.WriteString(c.Text)
				}
			}
		}
	}
	return b.String()
}
func (m Message) Reasoning() string {
	var b strings.Builder
	for _, p := range m.Parts {
		if p.Type == "reasoning" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}
func (m Message) Calls() []ToolCall {
	var calls []ToolCall
	for _, p := range m.Parts {
		if p.ToolCall != nil {
			calls = append(calls, *p.ToolCall)
		}
	}
	return calls
}
func (m Message) CallID() string {
	for _, p := range m.Parts {
		if p.ToolResult != nil {
			return p.ToolResult.CallID
		}
	}
	return ""
}
func Assistant(text string, calls ...ToolCall) Message {
	m := Message{Role: "assistant"}
	if text != "" {
		m = Text(m.Role, text)
	}
	for i := range calls {
		m.Parts = append(m.Parts, Part{Type: "tool_call", ToolCall: &calls[i]})
	}
	return m
}
func Result(id string, failed bool, content ...Part) Message {
	return Message{Role: "tool", Parts: []Part{{Type: "tool_result", ToolResult: &ToolResult{CallID: id, IsError: failed, Content: content}}}}
}

// Schema encodes a programmatically constructed JSON schema once at registration.
func Schema(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

func (u *Usage) Add(v Usage) {
	u.InputTokens += v.InputTokens
	u.OutputTokens += v.OutputTokens
	u.CachedInputTokens += v.CachedInputTokens
	u.ReasoningTokens += v.ReasoningTokens
}
