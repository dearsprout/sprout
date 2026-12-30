package web

import (
	webdata "github.com/dearsprout/sprout/internal/features/web/contract"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
	"slices"
	"testing"
)

func TestObservedURLsRequireSuccessfulReadAndMatchingRound(t *testing.T) {
	messages := []runagent.Item{
		runagent.Text("user", "Read https://example.org/user"),
		runagent.Assistant("https://example.org/guess", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{ID: "c", Name: "browser.search"}, Step: 1}}...),
		runagent.ToolResult("c", 1, toolresult.ToolCompleted, `{"results":[{"snippet":"https://example.org/guessed-by-search-model","url":"https://example.org/article?a=1&b=2"}]}`),
		runagent.ToolResult("c", 2, toolresult.ToolCompleted, `{"url":"https://example.org/wrong-round"}`),
		runagent.ToolResult("c", 1, toolresult.ToolNotDispatched, `{"url":"https://example.org/failure"}`),
		runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{ID: "w", Name: "file.write"}}, rttool.Call{ToolCall: llm.ToolCall{ID: "s", Name: "tool.load"}}}...),
		runagent.ToolResult("w", 0, toolresult.ToolCompleted, `{"url":"https://example.org/write"}`),
		runagent.ToolResult("s", 0, toolresult.ToolCompleted, `{"example":"https://example.org/schema"}`),
	}
	got := ObservedURLs(messages, true)
	want := []string{"https://example.org/user", "https://example.org/article?a=1&b=2"}
	if !slices.Equal(got, want) {
		t.Fatalf("sources = %q", got)
	}
	if got := ObservedURLs(messages, false); !slices.Equal(got, want[1:]) {
		t.Fatalf("child brief was treated as user evidence: %q", got)
	}
}

func TestSourceURLsPreserveExactParametersAndBalancedParentheses(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{`{"url":"https://example.org/a.pdf?q=x%20y&next=2!"}`, "https://example.org/a.pdf?q=x%20y&next=2!"},
		{"See [the page](https://example.org/A_(B)).", "https://example.org/A_(B)"},
		{"Read https://example.org/a\nthen discuss.", "https://example.org/a"},
	} {
		if got := webdata.SourceURLs(tc.text); !slices.Equal(got, []string{tc.want}) {
			t.Fatalf("%q: %q", tc.text, got)
		}
	}
}
