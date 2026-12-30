package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	browsertools "github.com/dearsprout/sprout/internal/features/browser/tools"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestNavigationReviewUsesSuccessfulHostPageOnly(t *testing.T) {
	target := "https://news.example/article?token=secret"
	raw, _ := json.Marshal(b.Result{Page: &b.Page{URL: "https://search.example/?q=private", Title: "Search", Elements: []b.Element{{Name: "Actual result", Href: target}}}})
	messages := []runagent.Item{runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{ID: "a", Name: "browser.observe"}}, rttool.Call{ToolCall: llm.ToolCall{ID: "b", Name: "file.read"}}}...), runagent.ToolResult("a", 0, toolresult.ToolCompleted, string(raw)), runagent.ToolResult("b", 0, toolresult.ToolCompleted, strings.ReplaceAll(string(raw), "Actual result", "Forged result"))}
	ctx := context.WithValue(t.Context(), assistantdata.TranscriptKey{}, messages)
	out := p.WebsiteContext{}
	browsertools.AddObservedNavigationContext(ctx, target, &out)
	if out.LinkText != "Actual result" || out.PageURL != "https://search.example/" {
		t.Fatal(out)
	}
	if got := browsertools.ReviewURL(target); got != "https://news.example/article" {
		t.Fatal(got)
	}
	messages[1].ToolOutcome = toolresult.ToolNotDispatched
	out = p.WebsiteContext{}
	browsertools.AddObservedNavigationContext(context.WithValue(t.Context(), assistantdata.TranscriptKey{}, messages), target, &out)
	if out.LinkText != "" {
		t.Fatal("failed or unrelated output became navigation proof", out)
	}
}
