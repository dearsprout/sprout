package activity

import (
	"encoding/json"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	"strings"
	"testing"

	data "github.com/dearsprout/sprout/internal/features/activity/contract"
)

func TestBuilderDisplayPath(t *testing.T) {
	_, facts := describe(data.Tool{}, fields{"path": "apps/0123456789abcdef0123456789abcdef/_context/design.md"}, nil)
	if !strings.Contains(strings.Join(facts, " "), "文件：_context/design.md") {
		t.Fatal(facts)
	}
}

func TestShortStepPreservesResult(t *testing.T) {
	for _, n := range []int{200, 201} {
		body := strings.Repeat("文", n-3) + "结果😀"
		step, _ := toolStep(data.Tool{Status: "completed", HasOutput: true, Output: body}, data.Work{}, data.Section{})
		job := data.Observation{Kind: data.StepSummary, Input: data.Input{Steps: []data.Evidence{{Index: 1, Detail: step.Report}}}}
		out, err := Decode(job, `{"actions":[{"index":1,"title":"检查","subtitle":"完成","report":"归纳结果"}]}`)
		if err != nil {
			t.Fatal(err)
		}
		report := out.Actions[0].Report
		if n == 200 && !strings.Contains(report, body) || n == 201 && report != "归纳结果" {
			t.Fatal(n, report)
		}
	}
}

func TestDelegationPreservesInstructions(t *testing.T) {
	task := "第一段\n\n" + strings.Repeat("保留每项要求。", 120)
	for _, resume := range []bool{false, true} {
		child := data.Work{ID: "child", Parent: "root", Kind: "subagent", DelegationTitle: "标题", Text: "备用正文", State: "running"}
		call := data.Tool{ID: "tool", WorkID: "root", Display: tooldata.Display{Style: tooldata.Dispatch}, Output: `{"id":"child"}`, Status: "completed", HasOutput: true}
		key := "task"
		if resume {
			key = "message"
			child.ResumedTaskID = "old"
			call.Display.Style = tooldata.Resume
			call.Output = `{"id":"old","resumed":true}`
		}
		raw, _ := json.Marshal(fields{key: task + "\npassword=private-value"})
		call.Arguments = string(raw)
		view := Project(data.Snapshot{Works: []data.Work{{ID: "root", State: "running"}, child}, Tools: []data.Tool{call}})
		found := false
		for _, step := range view.Steps {
			if step.ID == "dispatch:child" {
				found = true
				if step.Summarize || !strings.Contains(step.Report, task) || strings.Contains(step.Report, "private-value") {
					t.Fatal(step.Report)
				}
			}
		}
		if !found {
			t.Fatal("missing dispatch")
		}
	}
}

func TestBatchCheckDetails(t *testing.T) {
	_, _, detail := batchReceipt(fields{"operations": []any{"read index.html"}, "result": fields{"total": float64(123), "seg": []any{[]any{float64(17), "private source"}}}})
	if !strings.Contains(detail, "第 17 行") || !strings.Contains(detail, "123") || strings.Contains(detail, "private source") {
		t.Fatal(detail)
	}
}

func TestLongStepKeepsFailureTail(t *testing.T) {
	body := strings.Repeat("输出", 2000) + "\n最终失败：空间不足"
	step, _ := toolStep(data.Tool{Status: "failed", HasOutput: true, Output: body}, data.Work{}, data.Section{})
	if !step.Summarize || !strings.HasSuffix(step.Report, "最终失败：空间不足") {
		t.Fatal(step.Report)
	}
}

func TestMissingBatchReadSummary(t *testing.T) {
	_, summary, detail := batchReceipt(fields{"operations": []any{"read apps/task/index.html", "read apps/task/server.js"}, "missing": []any{"server.js"}})
	if !strings.Contains(summary, "读取成功 1 次，未找到 1 次") || !strings.Contains(detail, "未找到 server.js") || strings.Contains(detail, "apps/task/") {
		t.Fatal(summary, detail)
	}
}
