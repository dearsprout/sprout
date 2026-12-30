package assistant

import (
	"context"
	"github.com/dearsprout/sprout/internal/features/feed/editorial"
	agent "github.com/dearsprout/sprout/internal/features/feed/production"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"strings"
	"testing"
)

func TestFeedFilesScopeRevisionAndStageAuthority(t *testing.T) {
	ctx := context.WithValue(t.Context(), editorial.RecordsKey{}, editorial.WorkRecords(t.Context()))
	a, b := editorial.NewFeedFile(ctx, "writer-a", "draft"), editorial.NewFeedFile(ctx, "writer-b", "draft")
	invoke := func(f *editorial.FeedFile, stage, name, id, args string) string {
		t.Helper()
		for _, tool := range f.Tools(ctx, stage) {
			if tool.Schema.Name == name {
				result, err := tool.Run(ctx, rttool.Call{ToolCall: llm.ToolCall{Arguments: args, ID: id, Name: name}})
				if err != nil {
					t.Fatal(err)
				}
				return result
			}
		}
		t.Fatalf("tool missing %s", name)
		return ""
	}
	initial := `{"posts":[{"title":"原题","body_md":"原始事实","sources":[],"media":[]}]}`
	if got := invoke(a, "draft", "feed.write_file", "wrong", editorial.FeedEncode(map[string]any{"path": b.Path, "content": initial})); !strings.Contains(got, "path_not_assigned") {
		t.Fatal(got)
	}
	args := editorial.FeedEncode(map[string]any{"path": a.Path, "content": initial})
	first := invoke(a, "draft", "feed.write_file", "write", args)
	if !strings.Contains(first, `"revision":1`) || invoke(a, "draft", "feed.write_file", "write", args) != first {
		t.Fatal("non-idempotent initial write", first)
	}
	if got := invoke(a, "media", "feed.update_draft", "media", `{"changes":{"body_md":"改事实"}}`); !strings.Contains(got, "field_not_allowed") {
		t.Fatal(got)
	}
	if got := invoke(a, "taste", "feed.update_draft", "source", `{"changes":{"sources":[]}}`); !strings.Contains(got, "field_not_allowed") {
		t.Fatal(got)
	}
	if got := invoke(a, "taste", "feed.update_draft", "wrong-index", `{"finding_index":0,"changes":{"title":"错用索引"}}`); !strings.Contains(got, "invalid_arguments") {
		t.Fatal(got)
	}
	changed := invoke(a, "taste", "feed.update_draft", "edit", `{"revision":1,"changes":{"title":"新题"}}`)
	if !strings.Contains(changed, `"revision":2`) {
		t.Fatal(changed)
	}
	if got := invoke(a, "taste", "feed.update_draft", "stale", `{"revision":1,"changes":{"title":"覆盖"}}`); !strings.Contains(got, "revision_conflict") || !strings.Contains(got, "新题") {
		t.Fatal(got)
	}
	if got := invoke(a, "taste", "feed.update_draft", "noop", `{"revision":2,"changes":{"title":"新题"}}`); !strings.Contains(got, `"changed":false`) {
		t.Fatal(got)
	}
	recovered := editorial.NewFeedFile(ctx, "writer-a", "draft")
	v, err := recovered.Load(ctx)
	if err != nil || v.Revision != 2 || !strings.Contains(string(v.Content), "新题") {
		t.Fatal(v, err)
	}
	if raw, err := b.Completion(ctx, runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{Arguments: editorial.FeedEncode(map[string]any{"path": a.Path}), Name: "feed.finish_step"}}}...)); err == nil {
		t.Fatal("cross-seat completion accepted", string(raw))
	}
	other := editorial.NewFeedFile(t.Context(), "writer-a", "draft")
	v, err = other.Load(t.Context())
	if err != nil || v.Revision != 0 {
		t.Fatal("file crossed work scope", v, err)
	}
}
func TestFeedReportUpdatesValidateBeforeSaving(t *testing.T) {
	ctx := context.WithValue(t.Context(), editorial.RecordsKey{}, editorial.WorkRecords(t.Context()))
	f := editorial.NewFeedFile(ctx, "reporter", "report")
	initial := `{"findings":[{"synthesis":"已核实的事实","sources":[{"url":"https://example.com/source","title":null,"published_at":null}],"media":[]}]}`
	var write, update agent.Tool
	for _, tool := range f.Tools(ctx, "report") {
		if tool.Schema.Name == "feed.write_file" {
			write = tool
		}
		if tool.Schema.Name == "feed.update_report" {
			update = tool
		}
	}
	if _, err := write.Run(ctx, rttool.Call{ToolCall: llm.ToolCall{Arguments: editorial.FeedEncode(map[string]any{"path": f.Path, "content": initial}), ID: "w", Name: "feed.write_file"}}); err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{`{"changes":{"synthesis":"missing index"}}`, `{"finding_index":0,"post_index":0,"changes":{"synthesis":"wrong index"}}`, `{"finding_index":0,"remove_finding":true}`, `{"finding_index":0,"changes":{"synthesis":32}}`, `{"finding_index":0,"changes":{"sources":[]}}`, `{"finding_index":3,"changes":{"synthesis":"new"}}`} {
		got, err := update.Run(ctx, rttool.Call{ToolCall: llm.ToolCall{Arguments: args, ID: args, Name: "feed.update_report"}})
		if err != nil || !strings.Contains(got, "error") {
			t.Fatal(got, err)
		}
		a, err := f.Load(ctx)
		if err != nil || a.Revision != 1 {
			t.Fatal("invalid update committed", a, err)
		}
	}
	var v any
	if editorial.FeedDecode(`{} {}`, &v) == nil {
		t.Fatal("accepted trailing JSON")
	}
}
