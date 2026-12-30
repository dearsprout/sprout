package chat

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
)

func TestRepeatedReplyPrivateRevisionAndReplay(t *testing.T) {
	for _, tc := range []struct {
		first, last string
		calls       int
	}{{"  已交办。\n", "仅查看了进度。", 2}, {"已交办。", "已交办。", 2}, {"已交办。改稿中。", "已交办。改稿中。", 1}} {
		for _, voice := range []bool{false, true} {
			r := &assistantdata.Role{Agent: agent.Agent{ID: "main", Model: agent.Model{Ref: "local/test"}, Budget: agent.Budget{MaxSteps: 2}, Output: &agent.OutputSpec{}}, Input: agent.RunInput{RunID: "test", History: []agent.Item{agent.Assistant("已交办。")}, Input: []agent.Item{agent.Text("user", "再说一遍")}}}
			if voice {
				r.Work.VoiceCallID = "voice"
			}
			if err := previousTurn(t.Context(), r, []chatdata.Message{
				{Role: "assistant", Text: "已交办。", Cards: []chatdata.Card{{Title: "应用"}}},
				{Role: "assistant", Cards: []chatdata.Card{{Kind: "browser_run", ID: "window"}}},
			}); err != nil {
				t.Fatal(err)
			}
			script := &llmtest.Script{}
			for _, text := range []string{tc.first, tc.last} {
				script.Replies = append(script.Replies, llmtest.Reply{Response: llm.Response{Message: llm.Assistant(text)}, Events: []llm.StreamEvent{{Kind: llm.TextDelta, Text: text}, {Kind: llm.ItemCompleted}}})
			}
			runner := runtimetest.New(script, &agent.MemoryLog{})
			var visible string
			var completed int
			sink := func(e agent.Event) error {
				if e.Kind == agent.TextDelta {
					visible += e.Text
				}
				if e.Kind == agent.ItemCompleted {
					completed++
				}
				return nil
			}
			result, err := runner.Run(t.Context(), &r.Agent, r.Input, sink)
			if err != nil || len(script.Requests) != tc.calls || len(result.Final) != 1 || result.Final[0].Text() != tc.last || visible != tc.last || completed != 1 {
				t.Fatalf("通话=%t 可见=%q 请求=%d 错误=%v", voice, visible, len(script.Requests), err)
			}
			if tc.calls == 2 {
				req := script.Requests[1]
				if !strings.Contains(req.Messages[len(req.Messages)-1].Text(), "重复") {
					t.Fatal("没有复述提示")
				}
			}
			visible, completed = "", 0
			if err := runner.Replay(t.Context(), "test", 0, sink); err != nil || visible != tc.last || completed != 1 {
				t.Fatal("重连重复", visible, completed, err)
			}
		}
	}
}

func TestActionsUseOnlyBoundedHostFields(t *testing.T) {
	actions := []chatdata.RecentAction{{Tool: "subagent.send", ID: "个人资料", Status: "failed"}, {Tool: "私密工具名", Status: "completed"}, {Tool: "subagent.list", Status: "私密正文"}}
	for range 40 {
		actions = append(actions, chatdata.RecentAction{Tool: "subagent.list", ID: strings.Repeat("a", 32), Status: "completed"})
	}
	data := actionSummary(actions, func(s string) bool { return strings.HasPrefix(s, "subagent.") })
	var got []chatdata.RecentAction
	if len(data) > 2048 || json.Unmarshal([]byte(data), &got) != nil || len(got) != 12 || got[11].ID != "" || strings.Contains(data, "私密") || strings.Contains(data, "个人资料") {
		t.Fatal(data)
	}
}

func TestReconsideredReplySurvivesRestartAtStepLimit(t *testing.T) {
	for _, finalizing := range []bool{false, true} {
		agentSpec := agent.Agent{ID: "chat", Model: agent.Model{Ref: "local/test"}, Budget: agent.Budget{MaxSteps: 1}, Output: &agent.OutputSpec{}, Hooks: []hook.Hook{{Event: hook.BeforeStep, Handler: func(_ context.Context, p hook.Payload) (hook.Decision, error) {
			if p.Step == 2 {
				return hook.Decision{Verdict: hook.Wait, Ref: "stop"}, nil
			}
			return hook.Decision{Verdict: hook.Next}, nil
		}}}}
		if finalizing {
			agentSpec.Budget.ReserveLast = true
			agentSpec.Output.Final = &agent.FinalPolicy{Attempts: 1, Choice: llm.ToolChoice{Mode: "none"}, Project: func(_ context.Context, _ agent.Snapshot) ([]agent.Item, error) {
				return []agent.Item{agent.Text("user", "复述")}, nil
			}}
		}
		role := assistantdata.Role{Agent: agentSpec, Input: agent.RunInput{RunID: "chat", History: []agent.Item{agent.Assistant("原句")}, Input: []agent.Item{agent.Text("user", "复述")}}}
		if err := previousTurn(t.Context(), &role, []chatdata.Message{{Role: "assistant", Text: "原句"}}); err != nil {
			t.Fatal(err)
		}
		log := &agent.MemoryLog{}
		script := &llmtest.Script{Replies: []llmtest.Reply{{Response: llm.Response{Message: llm.Assistant("原句")}}, {Response: llm.Response{Message: llm.Assistant("原句")}}}}
		runner := runtimetest.New(script, log)
		got, err := runner.Run(t.Context(), &role.Agent, role.Input, nil)
		if err != nil || got.Wait == nil {
			t.Fatal("未在重答前中断", finalizing, err)
		}
		cp, items, _, err := log.Load(t.Context(), "chat")
		if err != nil || cp.ReconsideredAt != 1 || cp.Completed {
			t.Fatal("重答状态丢失", err)
		}
		role.Work.Resume = &workdata.Resume{Cursor: cp, Items: agent.View(items)}
		role.Agent.Hooks = nil
		if err := previousTurn(t.Context(), &role, nil); err != nil {
			t.Fatal(err)
		}
		got, err = runner.Run(t.Context(), &role.Agent, role.Input, nil)
		if err != nil || len(script.Requests) != 2 || len(got.Final) != 1 || got.Final[0].Text() != "原句" {
			t.Fatal("恢复后没有只重答一次", finalizing, err)
		}
		q := script.Requests[1]
		if !strings.Contains(q.Messages[len(q.Messages)-1].Text(), "重复") {
			t.Fatal("恢复后丢失重答提示")
		}
	}
}
