package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"io"
	"strings"
)

type responseOutput struct {
	Signature string `json:"encrypted_content"`
	Summary   []struct {
		Text string `json:"text"`
	} `json:"summary"`
	Type    string `json:"type"`
	Status  string `json:"status"`
	CallID  string `json:"call_id"`
	Name    string `json:"name"`
	Args    string `json:"arguments"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

type responseResult struct {
	Usage      tokenUsage        `json:"usage"`
	Model      string            `json:"model"`
	Status     string            `json:"status"`
	Output     []json.RawMessage `json:"output"`
	Error      json.RawMessage   `json:"error"`
	Incomplete struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
}

func responsesRequest(request llm.Request, model string) map[string]any {
	var input []any
	for _, m := range request.Messages {
		if m.Role == "user" {
			input = append(input, map[string]any{"role": "user", "content": multimodal(m.Parts, false)})
			continue
		}
		for _, p := range m.Parts {
			switch p.Type {
			case "tool_result":
				t := p.ToolResult
				input = append(input, map[string]any{"type": "function_call_output", "call_id": t.CallID, "output": multimodal(t.Content, false)})
			case "tool_call":
				c := p.ToolCall
				input = append(input, map[string]string{"type": "function_call", "call_id": c.ID, "name": c.Name, "arguments": c.Arguments})
			case "reasoning":
				item := map[string]json.RawMessage{}
				if p.Provider != nil && len(p.Provider.Data) > 0 {
					if json.Unmarshal(p.Provider.Data, &item) != nil || item == nil {
						continue
					}
				}
				item["type"] = json.RawMessage(`"reasoning"`)
				if p.Signature != "" {
					item["encrypted_content"], _ = json.Marshal(p.Signature)
				}
				input = append(input, item)
			case "text":
				input = append(input, map[string]string{"role": "assistant", "content": p.Text})
			}
		}
	}
	body := map[string]any{
		"model": model, "instructions": request.System, "input": input,
		"stream": true, "store": false,
	}
	if request.ToolChoice.Mode == "none" {
		body["tool_choice"] = "none"
	} else if len(request.Tools) > 0 {
		tools := make([]map[string]any, 0, len(request.Tools))
		for _, t := range request.Tools {
			tools = append(tools, map[string]any{
				"type": "function", "name": t.Name, "description": t.Description,
				"parameters": t.Parameters, "strict": t.Strict,
			})
		}
		body["tools"] = tools
		body["tool_choice"] = "auto"
		if request.ToolChoice.Mode == "required" {
			body["tool_choice"] = "required"
		}
		if request.ToolChoice.Name != "" {
			body["tool_choice"] = map[string]string{"type": "function", "name": request.ToolChoice.Name}
			body["parallel_tool_calls"] = false
		}
	}
	body["include"] = []string{"reasoning.encrypted_content"}
	if request.MaxOutputTokens > 0 {
		body["max_output_tokens"] = request.MaxOutputTokens
	}
	return body
}

func responsesMessage(result responseResult) (llm.Response, error) {
	if len(result.Error) > 0 && string(result.Error) != "null" {
		return llm.Response{}, streamFailure("responses upstream error", decodeProviderFailure(result.Error))
	}
	truncated := result.Status == "incomplete" && result.Incomplete.Reason == "max_output_tokens"
	m := llm.Response{Model: result.Model, Message: llm.Message{Role: "assistant"}}
	result.Usage.apply(&m.Usage)
	if !truncated && result.Status != "" && result.Status != "completed" {
		return llm.Response{}, errors.New("model response did not complete")
	}
	for _, raw := range result.Output {
		var item responseOutput
		if json.Unmarshal(raw, &item) != nil {
			return llm.Response{}, &llm.ProtocolError{Kind: llm.MalformedResponse, CallIndex: -1, Usage: m.Usage}
		}
		switch item.Type {
		case "reasoning":
			var summary strings.Builder
			for _, part := range item.Summary {
				summary.WriteString(part.Text)
			}
			m.Message.Parts = append(m.Message.Parts, llm.Part{Type: "reasoning", Text: summary.String(), Signature: item.Signature, Provider: &llm.ProviderMeta{Model: result.Model, Data: raw}})
		case "function_call":
			m.Message.Parts = append(m.Message.Parts, llm.Part{Type: "tool_call", ToolCall: &llm.ToolCall{ID: item.CallID, Name: item.Name, Arguments: item.Args}})
		case "message":
			for _, c := range item.Content {
				if c.Type == "output_text" {
					m.Message.Parts = append(m.Message.Parts, llm.Part{Type: "text", Text: c.Text})
				}
			}
		}
	}
	if truncated {
		return checkChat(m, "length")
	}
	return checkChat(m, "")
}

func decodeResponses(reader io.Reader) (llm.Response, error) {
	var result responseResult
	if err := decode(reader, &result); err != nil {
		return llm.Response{}, err
	}
	return responsesMessage(result)
}

func readResponsesStream(reader io.Reader, emit llm.StreamSink) (llm.Response, error) {
	// Keep one identity per output index even when an optional ID appears
	// only on the done event. Never leave a synthetic item active until EOF.
	meter, _ := reader.(*progressReader)
	names := make(map[int]string)
	itemIDs := make(map[int]string)
	itemID := func(index int, id string) string {
		if known := itemIDs[index]; known != "" {
			return known
		}
		if id == "" {
			id = fmt.Sprintf("output:%d", index)
		}
		itemIDs[index] = id
		return id
	}
	var result *responseResult
	err := readSSE(reader, func(data []byte) (bool, error) {
		var event struct {
			Type        string `json:"type"`
			ItemID      string `json:"item_id"`
			OutputIndex int    `json:"output_index"`
			Item        struct {
				ID   string `json:"id"`
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"item"`
			Delta    string         `json:"delta"`
			Response responseResult `json:"response"`
		}
		if err := json.Unmarshal(data, &event); err != nil {
			return false, &llm.ProtocolError{Kind: llm.MalformedResponse, CallIndex: -1}
		}
		switch event.Type {
		case "response.reasoning_text.delta", "response.reasoning_summary_text.delta":
			meter.text(event.Delta, "")
		case "response.function_call_arguments.delta":
			meter.arguments(names[event.OutputIndex], event.Delta)
		case "response.output_text.delta":
			meter.text("", event.Delta)
			if emit != nil && event.Delta != "" {
				id := itemID(event.OutputIndex, event.ItemID)
				return false, emit.Send(llm.StreamEvent{Kind: llm.TextDelta, ItemID: id, Text: event.Delta})
			}
		case "response.output_item.added":
			if event.Item.Type == "function_call" {
				names[event.OutputIndex] = event.Item.Name
				meter.arguments(event.Item.Name, "")
			}
			itemID(event.OutputIndex, event.Item.ID)
		case "response.output_item.done":
			id := itemID(event.OutputIndex, event.Item.ID)
			return false, emit.Send(llm.StreamEvent{Kind: llm.ItemCompleted, ItemID: id})
		case "response.completed":
			result = &event.Response
			return true, nil
		case "error":
			return false, streamFailure("responses stream reported an upstream error", decodeProviderFailure(data))
		case "response.failed":
			return false, streamFailure("responses stream reported an upstream error", decodeProviderFailure(event.Response.Error))
		case "response.incomplete":
			if len(event.Response.Output) > 0 {
				result = &event.Response
				result.Status = "incomplete"
				return true, nil
			}
			return false, streamFailure("responses stream did not complete", providerFailure{Code: event.Response.Incomplete.Reason})
		}
		return false, nil
	})
	if err != nil {
		return llm.Response{}, err
	}
	if result == nil {
		return llm.Response{}, &llm.ProtocolError{Kind: llm.IncompleteStream, CallIndex: -1}
	}
	return responsesMessage(*result)
}
