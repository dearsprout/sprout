package assistant

import (
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"encoding/json"

	inference "github.com/dearsprout/sprout/internal/adapters/model"

	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestSummaryCorrectionIsBoundedAndEvidenceOnly(t *testing.T) {
	for _, tc := range []struct{ name, first, second, want string }{
		{"tool correction", "tool", "text", ""}, {"empty correction", "empty", "text", ""},
		{"tools exhausted", "tool", "tool", "summary_attempted_tools"}, {"empty exhausted", "empty", "empty", "summary_empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := 0
			store := &workStore{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n++
				var body map[string]any
				_ = decodeModelFixture(r.Body, &body)
				raw, _ := json.Marshal(body)
				if body["tool_choice"] != "none" || body["tools"] != nil || strings.Contains(string(raw), "OLD_SCHEMA") || strings.Contains(string(raw), "WINDOW_METADATA") || !strings.Contains(string(raw), "VERIFIED-SOURCE") || !strings.Contains(string(raw), "上海") {
					t.Errorf("unsafe/incomplete summary input: %s", raw)
				}
				messages := body["messages"].([]any)
				last := messages[len(messages)-1].(map[string]any)
				if last["role"] != "user" || last["content"] != "当前用户消息（只回答这一条）\n查一下今天的天气" || !strings.Contains(string(raw), "上海的天气已答复") {
					t.Errorf("unexpected summary sequence: %s", raw)
				}
				if !store.last.Active || store.last.FinalAttempts != n {
					t.Error("attempt not reserved")
				}
				mode := tc.first
				if n > 1 {
					mode = tc.second
				}
				if n > 2 {
					t.Error("unbounded correction")
				}
				switch mode {
				case "tool":
					packageIndependentReply(w, []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"url":"https://example.test","action":"open"}`, ID: "forbidden", Name: "browser.manage_windows"}}})
				case "empty":
					w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":""}}]}`))
				default:
					packageIndependentReply(w, nil)
				}
			}))
			defer server.Close()
			cp := runFixture{Version: 1,
				System: "OLD_SCHEMA",
				Rounds: maxRounds,
				Messages: []runagent.Item{
					runagent.Text("user", "我问上海的天气"), runagent.Text("assistant", "上海的天气已答复"), runagent.Text("user", "查一下今天的天气"),
					runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{ID: "open", Name: "browser.manage_windows"}}, rttool.Call{ToolCall: llm.ToolCall{ID: "read", Name: "browser.observe"}}}...),
					runagent.ToolResult("open", 0, "", `{"run":{"id":"WINDOW_METADATA"}}`),
					runagent.ToolResult("read", 0, "", `{"page":{"url":"https://example.test","text":"VERIFIED-SOURCE"}}`),
				},
				Effects: []string{`browser.manage_windows {"id":"WINDOW_METADATA"}`},
			}
			data, _ := json.Marshal(cp)
			work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat"}, Work: job.Work[workdata.Resume]{Resume: fixtureResume(data)}}
			runtime := newTestRuntime(store, inference.Config{Endpoint: server.URL, Model: "fixture"}, nil, nil, nil, nil)
			if err := runtime.execute(t.Context(), work); err != nil {
				t.Fatal(err)
			}
			if n != 2 || store.failure != tc.want || strings.Contains(store.result, "WINDOW_METADATA") {
				t.Fatalf("requests=%d result=%q failure=%q", n, store.result, store.failure)
			}
			if tc.want != "" {
				if store.result == "" || !strings.Contains(store.result, "未能完成") {
					t.Fatal("failure hidden")
				}
				data, _ = json.Marshal(store.last)
				work.Resume = fixtureResume(data)
				if err := runtime.execute(t.Context(), work); err != nil {
					t.Fatal(err)
				}
				if n != 2 || store.failure != tc.want {
					t.Fatal("restart refreshed summary allowance or lost reason")
				}
			}
		})
	}
}

func TestSummaryKeepsPublicResearchSeparateFromBrowserWindowReceipts(t *testing.T) {
	cp := runFixture{Messages: []runagent.Item{
		runagent.Text("user", "research"),
		runagent.Assistant("", []rttool.Call{rttool.Call{ToolCall: llm.ToolCall{ID: "search", Name: "browser.search"}}, rttool.Call{ToolCall: llm.ToolCall{ID: "read", Name: "browser.open"}}, rttool.Call{ToolCall: llm.ToolCall{ID: "window", Name: "browser.manage_windows"}}}...),
		runagent.ToolResult("search", 0, "", `{"results":[{"title":"SEARCH_EVIDENCE"}]}`),
		runagent.ToolResult("read", 0, "", `{"text":"READ_EVIDENCE"}`),
		runagent.ToolResult("window", 0, "", `{"runs":[{"id":"WINDOW_METADATA"}]}`),
	},
		Effects: []string{"browser.manage_windows window", "browser.research task"},
	}
	effects, browser := visibleEffects(cp.Effects)
	if !browser || len(effects) != 1 || effects[0] != "browser.research task" {
		t.Fatal(effects, browser)
	}
	raw, _ := json.Marshal(summaryEvidence(cp))
	for _, want := range []string{"SEARCH_EVIDENCE", "READ_EVIDENCE"} {
		if !strings.Contains(string(raw), want) {
			t.Fatal(string(raw))
		}
	}
	if strings.Contains(string(raw), "WINDOW_METADATA") {
		t.Fatal(string(raw))
	}
}

func TestBudgetSummarySeparatesAnsweredQuestionsFromScreenshotRequest(t *testing.T) {
	for _, quoted := range []bool{false, true} {
		current := runagent.Text("user", "截个图给我").WithQuoted(quoted).WithQuotedData([]string{"引用内容"})
		cp := runFixture{Messages: []runagent.Item{
			runagent.Text("user", "有哪些卡片模板？"), runagent.Assistant("已列出卡片模板"),
			runagent.Text("user", "百炼 Token Plan 能用吗？"), runagent.Assistant("已核实套餐" + strings.Repeat("详", 1000) + "过长答案结尾"),
			runagent.Text("user", "Kimi 是不是最强模型？"), runagent.Assistant("各有侧重").WithReasoning("隐藏推理"),
			runagent.Text("system", "过期指令"), current,
			runagent.Assistant("中间回复", rttool.Call{ToolCall: llm.ToolCall{ID: "shot", Name: "browser.observe"}}),
			runagent.ToolResult("shot", 1, "", `{"error":"截图失败"}`),
		}}
		got := summaryEvidence(cp)
		if len(got) != 3 || !got[0].Quoted || !got[1].Quoted || got[0].TrustedInstruction || got[1].TrustedInstruction || got[1].Source != "system" || !strings.Contains(got[1].Text(), "截图失败") {
			t.Fatalf("bad evidence: %+v", got)
		}
		for _, want := range []string{"仅作背景", "卡片模板", "已列出", "百炼 Token Plan", "已核实套餐", "Kimi", "各有侧重", "已截断"} {
			if !strings.Contains(got[0].Text(), want) {
				t.Errorf("missing %s", want)
			}
		}
		for _, omit := range []string{"过长答案结尾", "隐藏推理", "中间回复", "过期指令", "截个图给我"} {
			if strings.Contains(got[0].Text(), omit) {
				t.Errorf("leaked %s", omit)
			}
		}
		last := got[2]
		if last.Source != "user" || last.Text() != "当前用户消息（只回答这一条）\n截个图给我" || last.Quoted != quoted || len(last.QuotedData) != 1 || last.QuotedData[0] != "引用内容" {
			t.Fatalf("current request: %+v", last)
		}
	}
}
