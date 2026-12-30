package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permission "github.com/dearsprout/sprout/internal/security/review/permission"
	web "github.com/dearsprout/sprout/internal/shared/publicweb"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
	"strings"
)

func TestPublicReadCanonicalIDsAndImmutableContinuation(t *testing.T) {
	store, err := sqlite.Open(t.Context(), t.TempDir()+"/test.db", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	reads := 0
	r := New(store, nil, nil, nil, nil, nil, WithPublicReader(func(_ context.Context, u string) (web.Page, error) {
		reads++
		p := web.Page{URL: u, FinalURL: u, Status: "success", Complete: true, RetrievedAt: time.Now()}
		for i := 0; i < 70; i++ {
			p.Paragraphs = append(p.Paragraphs, web.Paragraph{Index: i + 1, Text: fmt.Sprintf("line %d capture %d", i, reads)})
		}
		return p, nil
	}))
	w := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat", Text: "Read https://example.org/source"}}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"url_id":"https://example.org/source"}`, ID: "r1", Name: "browser.open"}, Step: 1}
	got := r.ExecuteAuthorized(t.Context(), w, call, permission.Action{})
	if got.Outcome != toolresult.ToolCompleted {
		t.Fatal(got)
	}
	var first webcap.View
	if err = json.Unmarshal([]byte(got.Content), &first); err != nil {
		t.Fatal(err)
	}
	if first.NextLine == nil || *first.NextLine != 40 || first.TotalLines != 70 || first.SnapshotID == "" {
		t.Fatal(first)
	}
	ctx := assistantdata.WithTranscript(t.Context(), []runagent.Item{runagent.Assistant("", []rttool.Call{call}...), runagent.ToolResult(call.ID, 1, got.Outcome, got.Content)})
	for name, args := range map[string]string{
		"browser.find":                fmt.Sprintf(`{"url_id":%q,"pattern":"line 42"}`, first.URLID),
		"browser.lookup_citation_url": fmt.Sprintf(`{"url_id":%q}`, first.URLID),
	} {
		c := rttool.Call{ToolCall: llm.ToolCall{Name: name, ID: "lookup", Arguments: args}}
		out := r.ExecuteAuthorized(ctx, w, c, permission.Action{})
		if out.Outcome != toolresult.ToolCompleted || name == "browser.find" && !strings.Contains(out.Content, `"index":42`) || name != "browser.find" && !strings.Contains(out.Content, "https://example.org/source") {
			t.Fatal(out)
		}
	}
	call.ID = "r2"
	call.Arguments = fmt.Sprintf(`{"url_id":%q,"line_start":40}`, first.URLID)
	got = r.ExecuteAuthorized(ctx, w, call, permission.Action{})
	if got.Outcome != toolresult.ToolCompleted {
		t.Fatal(got)
	}
	var second webcap.View
	_ = json.Unmarshal([]byte(got.Content), &second)
	if reads != 1 || second.Paragraphs[0].Text != "line 40 capture 1" || second.NextLine != nil {
		t.Fatal(second, reads)
	}
	foreign := w
	foreign.SessionID = "foreign"
	if got := r.ExecuteAuthorized(ctx, foreign, call, permission.Action{}); got.Outcome == toolresult.ToolCompleted {
		t.Fatal("cross-session snapshot read")
	}
	call.Arguments = fmt.Sprintf(`{"url_id":%q,"max_age_minutes":0}`, first.URLID)
	got = r.ExecuteAuthorized(ctx, w, call, permission.Action{})
	if got.Outcome != toolresult.ToolCompleted || reads != 2 {
		t.Fatal(got, reads)
	}
	for _, args := range []string{`{"url":"https://example.org/source"}`, `{"url_id":"uunknown"}`, `{"url_id":"https://example.org/source","line_start":-1}`} {
		call.Arguments = args
		if result := r.ExecuteAuthorized(ctx, w, call, permission.Action{}); result.Outcome == toolresult.ToolCompleted {
			t.Fatal(args, result)
		}
	}
}
