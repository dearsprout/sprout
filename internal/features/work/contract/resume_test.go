package contract

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type previousRun struct{ w Work }

func (p previousRun) WorkByID(context.Context, string, string) (Work, error) {
	return p.w, nil
}

func TestResumeExtractOmitsSourceAndReasoning(t *testing.T) {
	old := Work{Submission: Submission{Kind: "subagent", ID: "old", Text: "用户说要日历", DelegationRole: DelegationAppBuilder}}
	var items []agent.Item
	for i := range 208 {
		call := tool.Call{Step: i + 1, ToolCall: llm.ToolCall{ID: fmt.Sprint(i), Name: "file.write", Arguments: strings.Repeat("旧源码", 6000)}}
		text, result := "", "旧源码"
		if i%2 == 1 {
			call.Name = "app_builder.audit"
			result = fmt.Sprintf(`{"hint":"检查%d","queries":{"内容":"旧源码"}}`, i)
		}
		if i == 206 {
			text = "确定单栏。试过双栏，因为窄屏溢出而放弃。"
		}
		items = append(items, agent.Assistant(text, call).WithReasoning("思考原文"), agent.ToolResult(call.ID, i+1, toolresult.ToolCompleted, result, media.ModelImage{Data: []byte("旧图")}))
	}
	old.Resume = &Resume{Items: items}
	next := old
	next.ID = "next"
	next.DelegationTaskID = old.ID
	next.PreviousRunID = old.ID
	got, err := ResumeContext(t.Context(), previousRun{old}, next, nil)
	if err != nil || len(got.Text()) > SummaryBudget || !utf8.ValidString(got.Text()) || !got.Quoted || got.TrustedInstruction || len(got.Images) > 0 || len(got.Calls()) > 0 || len(got.SourceURLs) > 0 {
		t.Fatal(err, got)
	}
	for _, key := range []string{"用户说要日历", "确定单栏", "放弃", "检查207"} {
		if !strings.Contains(got.Text(), key) {
			t.Fatal(key, got.Text())
		}
	}
	for _, key := range []string{"旧源码", "思考原文", "旧图", "检查205"} {
		if strings.Contains(got.Text(), key) {
			t.Fatal(key)
		}
	}
}
