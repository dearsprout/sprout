package builder

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	files "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

type editableReview struct{ *reviewFixture }

func (f editableReview) ModifyForModel(_ context.Context, r files.ModelFileRequest) (string, error) {
	if r.Content == "bad" {
		return "", errors.New("修改失败")
	}
	return "已修改", nil
}

func TestAuditReminderPersistsOncePerSuccessfulOperation(t *testing.T) {
	x, f := newReview(t)
	x.Files = editableReview{f}
	modify := func(i int, content string) tool.Result {
		c := tool.Call{ToolCall: llm.ToolCall{ID: fmt.Sprint(i), Name: "file.write"}, Step: i}
		a, err := tool.DecodeArguments(`{"path":"apps/build/index.html","content":"`+content+`"}`, 1024)
		if err != nil {
			t.Fatal(err)
		}
		result, err := x.file(t.Context(), c, a)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if !modify(0, "bad").IsError || f.b.EditsSinceAudit != 0 {
		t.Fatal("失败计数")
	}
	for i := 1; i <= 6; i++ {
		result := modify(i, "ok")
		if result.IsError || strings.Contains(result.Text, "app_builder.audit") != (i%3 == 0) || f.b.EditsSinceAudit != i {
			t.Fatal(i, result)
		}
		x.build = f.b
		if again := modify(i, "ok"); again.Text != result.Text || f.b.EditsSinceAudit != i {
			t.Fatal("重放重复计数", i)
		}
	}
	runAudit(t, x, 7)
	if f.b.EditsSinceAudit != 0 || strings.Contains(modify(8, "ok").Text, "app_builder.audit") {
		t.Fatal("没有归零")
	}
}

func TestResumeRequiresFullEvidenceThenIncrementalReview(t *testing.T) {
	x, f := newReview(t)
	runAudit(t, x, 1)
	x.build.Resume("改为按周")
	if x.build.Reviewed() || x.build.ContentReview == nil || len(x.build.ReviewSources) == 0 {
		t.Fatal("审查状态")
	}
	var content, security []string
	observe := func(dst *[]string) func(context.Context, observation.Task) (string, error) {
		return func(_ context.Context, task observation.Task) (string, error) {
			*dst = append(*dst, task.Input[0].Text())
			return "VERDICT: pass", nil
		}
	}
	x.ObserveImages, x.ObserveText = observe(&content), observe(&security)
	runAudit(t, x, 2)
	runAudit(t, x, 3)
	f.html = `<!doctype html><html lang="zh-CN"><head></head><body>周报</body></html>`
	runAudit(t, x, 4)
	for i, inputs := range [][]string{content, security} {
		if len(inputs) != i+1 || !strings.Contains(inputs[0], "改为按周") || !strings.Contains(inputs[0], "previous_review") || strings.Contains(inputs[0], `"repair"`) || i == 1 && !strings.Contains(inputs[1], `"repair"`) {
			t.Fatal(inputs)
		}
	}
}
