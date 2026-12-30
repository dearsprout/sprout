package model

import (
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"testing"
)

func TestExplicitToolProhibition(t *testing.T) {
	for _, makeRequest := range []func(llm.Request, string) map[string]any{Config{}.chatRequest, responsesRequest} {
		for _, tools := range [][]llm.Tool{nil, {{Name: "browser.act"}}} {
			body := makeRequest(llm.Request{ToolChoice: llm.ToolChoice{Mode: "none"}, Tools: tools}, "fixture")
			if body["tool_choice"] != "none" || body["tools"] != nil {
				t.Fatalf("tools not prohibited: %v", body)
			}
		}
	}
}

func TestForcedFunctionUsesProviderWireFormat(t *testing.T) {
	req := llm.Request{ToolChoice: llm.ToolChoice{Mode: "tool", Name: "browser.report"}, Tools: []llm.Tool{{Name: "browser.report"}}}
	chat := Config{}.chatRequest(req, "fixture")
	choice := chat["tool_choice"].(map[string]any)
	if choice["type"] != "function" || choice["function"].(map[string]string)["name"] != "browser.report" || chat["parallel_tool_calls"] != false {
		t.Fatal(chat)
	}
	response := responsesRequest(req, "fixture")
	if response["tool_choice"].(map[string]string)["name"] != "browser.report" || response["parallel_tool_calls"] != false {
		t.Fatal(response)
	}
	req.ToolChoice = llm.ToolChoice{Mode: "none"}
	for _, f := range []func(llm.Request, string) map[string]any{Config{}.chatRequest, responsesRequest} {
		if b := f(req, "fixture"); b["tool_choice"] != "none" || b["tools"] != nil {
			t.Fatal(b)
		}
	}
}
