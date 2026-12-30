package activity

import (
	"strings"
	"testing"
	"unicode/utf8"

	data "github.com/dearsprout/sprout/internal/features/activity/contract"
)

func TestActivitySummaryRemovesMarkersIDsAndMarkup(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"[[widget:card-1]]\n\n已经完成。已写入资料。第三句。\n\n其他段落", "已经完成。已写入资料。"},
		{"结果[[artifact:123]]已保存。\n\n第二段", "结果已保存。"},
		{"已完成。work_id:abcdefghijkl\n\n下个段落", "已完成。"},
		{"已完成。0123456789abcdef0123456789abcdef", "已完成。"},
		{"[[widget:id]]\n&lt;script&gt;secret&lt;/script&gt;\n要点。\n\n其余", "要点。"},
		{"完成。" + strings.Repeat("😀", 210), "完成。"},
		{strings.Repeat("😀", 210), strings.Repeat("😀", 199) + "…"},
		{"已核算。过程如下：\n\n1. 核对", "已核算。"},
		{"已完成核算，过程和结果如下：", "已完成核算。"},
		{"共找到 4 个应用：", "共找到 4 个应用。"},
		{"tool wire name collision: one and two", "工具名称冲突，无法继续执行任务。"},
		{"model recovery exhausted (provider, 2/2): llm: HTTP failure", "模型调用重试后仍未成功，任务未完成。"},
		{"model judgment safety_output: invalid_result", "输出安全检查未能得到有效结果，任务未完成。"},
	} {
		if got := Summary(tc.raw); got != tc.want || utf8.RuneCountInString(got) > 200 {
			t.Fatalf("got %q, want %q", got, tc.want)
		}
	}
	if got := Clean("结果可用。\n参数 paths: [\"sprout\"]\n保留 FP[148] 和第 [82] 行。", 300); got != "结果可用。\n保留 FP[148] 和第 [82] 行。" {
		t.Fatal(got)
	}
	if got := Clean(`["private-content"]`, 300); got != "" {
		t.Fatal(got)
	}
	task := data.Observation{Kind: data.StepSummary, Input: data.Input{Steps: []data.Evidence{{Index: 7}}}}
	for _, raw := range []string{`{"actions":[{"index":8,"title":"读取","subtitle":"完成","report":"资料"}]}`,
		`{"actions":[{"index":7,"title":"读取","subtitle":"完成","report":"{\"password\":\"secret\"}"}]}`,
		`{"actions":[{"index":7,"title":"读取","subtitle":"完成","report":"&lt;html&gt;"}]}`,
		`{"actions":[{"index":7,"title":"执行操作","subtitle":"完成","report":"读取资料"}]}`,
	} {
		if _, err := Decode(task, raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestActivityKeepsNumericResults(t *testing.T) {
	child := childEnd(data.Work{State: "completed", Result: "3973"}, data.Section{})
	if child.Subtitle != "3973" || child.Report != "3973" {
		t.Fatal(child)
	}
}
