package policies

import (
	"encoding/json"
	"strings"
	"testing"

	data "github.com/dearsprout/sprout/internal/features/activity/contract"
)

func step(t data.Tool) data.Step {
	t.ID = "t"
	t.WorkID = "w"
	return New().Activity.Project(data.Snapshot{RootID: "w", Works: []data.Work{{ID: "w", State: "running"}}, Tools: []data.Tool{t}}).Steps[0]
}
func TestResumedTaskDispatch(t *testing.T) {
	view := New().Activity.Project(data.Snapshot{RootID: "turn", Works: []data.Work{
		{ID: "turn", Kind: "chat", State: "running"},
		{ID: "run", Parent: "turn", Kind: "subagent", State: "running", DelegationTitle: "周报", ResumedTaskID: "original"},
	}, Tools: []data.Tool{
		{ID: "send", WorkID: "turn", Name: "subagent.send", Status: "completed", Output: `{"id":"original","resumed":true}`, HasOutput: true},
		{ID: "append", WorkID: "turn", Name: "subagent.send", Status: "completed", Output: `{"id":"original","appended":true}`, HasOutput: true},
	}})
	var titles []string
	for _, step := range view.Steps {
		titles = append(titles, step.Title)
	}
	got := strings.Join(titles, ",")
	if strings.Count(got, "恢复原任务") != 1 || !strings.Contains(got, "子任务继续") || !strings.Contains(got, "补充子任务说明") || strings.Contains(got, "派出子任务") {
		t.Fatal(got)
	}
}

func TestActivityToolFallback(t *testing.T) {
	tests := []struct{ name, args, result, want string }{
		{"file.read", `{"path":"docs/avatar-videos.md","token":"private-token"}`, "file content", "读取 avatar-videos.md"},
		{"browser.search", `{"primary_query":{"query":"杭州天气"}}`, `{"results":[{"title":"气象台"}]}`, "搜索：杭州天气"},
		{"browser.open", `{"url_id":"u123"}`, `{"url":"https://example.com/path?api_key=private-key","html":"\u003cdiv\u003e"}`, "打开 example.com"},
		{"browser.open", `{"url":"https://example.com/"}`, "", "打开 example.com"},
		{"file.edit", `{"path":"workspace/内容.md","new_text":"private-content"}`, `{"ok":true}`, "修改 内容.md"},
		{"connector.invoke", `{"connector_id":"weread","command":"shelf","arguments":{"api_key":"private-key"}}`, `{"items":[{"id":"a"}]}`, "查看微信读书书架"},
		{"connector.invoke", `{"connector_id":"github","argv":["pr","list","-R","o/r"]}`, `{"exitCode":0,"stdout":[]}`, "查看GitHub数据"},
		{"tool.load", `{"paths":["skill","browser"]}`, "Loaded 2 namespaces. Full schemas:\n[{\"key\":\"private-schema\"}]", "加载工具 skill、browser"},
		{"process.exec", `{"command":"python3 private-file","purpose":"汇总日报数据"}`, `{"exitCode":0,"cwd":"/private-path"}`, "汇总日报数据"},
		{"process.exec", `{"command":"df -h /private-dir","purpose":"df -h /private-dir"}`, `{"exitCode":0}`, "查看磁盘空间"},
		{"process.exec", `{"command":"echo private-command"}`, `{"exitCode":0,"stdout":"private-output"}`, "运行本机命令"},
		{"widget.create", `{"display_text":"行程","html":"\u003cbody\u003eprivate-content"}`, `{"embed_token":"private-token"}`, "创建卡片 行程"},
		{"widget.read", `{"widget_id":"private-id"}`, `{"display_text":"行程","html":"private-content","state":{"a":"private-data"}}`, "读取卡片 行程"},
		{"widget.revise", `{"edits":[{"old_text":"private-content","new_text":"private-edit"}]}`, `{"embed_token":"private-token"}`, "修改卡片"},
	}
	for _, tc := range tests {
		s := step(data.Tool{Name: tc.name, Arguments: tc.args, Output: tc.result, HasOutput: true, Status: "completed"})
		wantSubtitle := "已完成"
		switch tc.name {
		case "file.read":
			wantSubtitle = "返回 12 个字符"
		case "file.edit":
			wantSubtitle = "已修改文件"
		case "process.exec":
			wantSubtitle = "退出码 0"
			if strings.Contains(tc.result, "stdout") {
				wantSubtitle += "，标准输出 1 行"
			}
		}
		if s.Title != tc.want || s.Subtitle != wantSubtitle || s.Report == "" {
			t.Fatalf("%s: %+v", tc.name, s)
		}
		for _, bad := range []string{"private-", "{", "}", `\u003c`, "&lt;", "<body", "api_key"} {
			if strings.Contains(s.Report+s.Title, bad) {
				t.Fatalf("%s leaked %q: %s", tc.name, bad, s.Report)
			}
		}
	}
	bad := step(data.Tool{Name: "file.read", Arguments: `{"path":"a.txt"}`, Output: `{"error":{"message":"无权访问 password=private-value"}}`, Status: "failed", HasOutput: true})
	if bad.Status != "failed" || !strings.HasPrefix(bad.Subtitle, "失败：无权访问") || strings.Contains(bad.Report, "private-value") {
		t.Fatal(bad)
	}
}

func TestActivityFlatDelegationMarkers(t *testing.T) {
	s := data.Snapshot{RootID: "r", Works: []data.Work{
		{ID: "r", State: "completed", Kind: "chat", Created: "2025-01-01T00:00:00Z"},
		{ID: "a", Parent: "r", DelegationTitle: "查天气", State: "completed", Result: "晴天。", Created: "2025-01-01T00:00:01Z", Updated: "2025-01-01T00:00:06Z"},
		{ID: "c", Parent: "r", Kind: "continuation", State: "completed", Result: "今日晴天。", Created: "2025-01-01T00:00:07Z"},
		{ID: "b", Parent: "a", DelegationTitle: "查湿度", State: "failed", Error: "站点未响应", Created: "2025-01-01T00:00:03Z", Updated: "2025-01-01T00:00:05Z"},
	}, Tools: []data.Tool{
		{ID: "x", Name: "subagent.spawn", Output: `{"id":"a"}`, HasOutput: true, Status: "completed", WorkID: "r"},
		{ID: "y", Name: "file.read", Arguments: `{"path":"weather.md"}`, WorkID: "a", Created: "2025-01-01T00:00:02Z", HasOutput: true, Status: "completed"},
	}}
	v := New().Activity.Project(s)
	if len(v.Sections) != 3 || v.Sections[0].Title != "主任务" || v.Sections[1].Title != "子任务 01 · 查天气" || v.Sections[2].Title != "子任务 02 · 查湿度" || v.Thread.FinishMessage != "今日晴天。" {
		t.Fatal(v)
	}
	groups := map[string][]string{}
	for _, step := range v.Steps {
		groups[step.SectionKey] = append(groups[step.SectionKey], step.Title)
	}
	for key, want := range map[string]string{"r": "派出子任务：查天气,派出子任务：查湿度", "a": "子任务开始,读取 weather.md,子任务成功", "b": "子任务开始,子任务失败"} {
		if strings.Join(groups[key], ",") != want {
			t.Fatal(groups)
		}
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), "depth") || strings.Contains(string(raw), "parent_section") || !strings.Contains(string(raw), `"subtitle":"站点未响应"`) {
		t.Fatal(string(raw))
	}
}

func TestAuditActivityKeepsVerdicts(t *testing.T) {
	for _, tc := range []struct{ reviews, title, why string }{
		{`{"content":{"status":"rejected","issues":["[建议] 调色","[必须修复] 手机卡片粘连。"]},"security":{"status":"passed"}}`, "审查未通过", "手机卡片粘连"},
		{`{"content":{"status":"passed"},"security":{"status":"incomplete"},"unavailable":{"安全":"超时"}}`, "审查未完成", "安全审查未完成，超时"},
		{`{"content":{"status":"improve"},"security":{"status":"passed"},"releasedWithImprovements":true}`, "复审放行，保留改进建议", "内容审查需改进"},
		{`{"content":{"status":"passed"},"security":{"status":"passed"}}`, "内容和安全审查通过", "安全审查通过"},
	} {
		s := step(data.Tool{Name: "app_builder.audit", Output: `{"reviews":` + tc.reviews + `}`, HasOutput: true, Status: "completed"})
		if s.Title != tc.title || !strings.Contains(s.Report, tc.why) || s.Summarize {
			t.Fatal(s)
		}
	}
}

func TestActivityReceiptDetails(t *testing.T) {
	for _, tc := range []struct{ name, args, result, title, detail string }{
		{"tool.exec", "{}", `{"operations":["read apps/a/index.html","edit apps/a/server.js"],"result":{"hits":["private-data"]}}`, "读写 index.html、server.js", "返回 1 处匹配"},
		{"file.apply_patch", "{}", `{"operations":["edit apps/a/index.html"],"result":null}`, "修改 index.html", "变更 1 次"},
		{"file.read", `{"path":"workspace/计划.md"}`, "你好", "读取 计划.md", "返回 2 个字符"},
		{"file.edit", `{"path":"workspace/计划.md","old_text":"原文","new_text":"新"}`, "OK", "修改 计划.md", "每处替换 2 个字符为 1 个字符"},
		{"process.exec", `{"command":"go test ./..."}`, `{"exitCode":0,"stdout":"ok  \tprivate-data\n","durationMs":123}`, "运行 Go 测试", "1 个包通过"},
	} {
		s := step(data.Tool{Name: tc.name, Arguments: tc.args, Output: tc.result, HasOutput: true, Status: "completed"})
		if s.Title != tc.title || !strings.Contains(s.Subtitle, tc.detail) || strings.Contains(s.Report, "private-data") || s.Summarize {
			t.Fatalf("%s: %+v", tc.name, s)
		}
	}
}

func TestActivityCommandEvidence(t *testing.T) {
	s := step(data.Tool{Name: "process.exec", Arguments: `{"command":"df -h /private-path"}`, Output: `{"exitCode":0,"stdout":"Filesystem Size Used Avail Capacity Mounted on\nprivate-disk 1.8Ti 13Gi 1.3Ti 1% /private-path\n","durationMs":44}`, HasOutput: true, Status: "completed"})
	if !strings.Contains(s.Subtitle, "可用 1.3Ti") || strings.Contains(s.Report, "private-") {
		t.Fatal(s)
	}
	s = step(data.Tool{Name: "process.exec", Arguments: `{"command":"ls private-path"}`, Output: `{"exitCode":1,"stderr":"private-path: Permission denied"}`, HasOutput: true, Status: "failed"})
	if !strings.Contains(s.Subtitle, "权限不足") || strings.Contains(s.Report, "private-") || s.Status != "failed" {
		t.Fatal(s)
	}
}

func TestCombinedAuditActivity(t *testing.T) {
	call := data.Tool{Name: "app_builder.exit", Arguments: `{"audit_and_submit":true}`, Status: "not_dispatched", HasOutput: true, Output: `{"reviews":{"content":{"status":"passed"},"security":{"status":"rejected","issues":["[必须修复] .sp-head { align-items: baseline } 间距重叠。"]}}}`}
	s := step(call)
	if s.Title != "审查未通过" || !strings.Contains(s.Report, "间距重叠") || s.Summarize {
		t.Fatal(s)
	}
	call.Status = "completed"
	call.Output = `{"status":"success","summary":"已修复间距"}`
	s = step(call)
	if s.Report != "已修复间距" || s.Summarize {
		t.Fatal(s)
	}
}
