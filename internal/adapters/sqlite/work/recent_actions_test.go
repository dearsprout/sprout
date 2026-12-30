package work_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestRecentActionsOnlyPreviousTurnReceipts(t *testing.T) {
	s, ctx := sqltest.Database(t)
	main, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	submit := func() workdata.Work {
		w, e := s.Submit(ctx, workdata.Submission{SessionID: main.ID, Text: "继续"})
		sqltest.Require(t, e)
		return sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
	}
	first := submit()
	id := strings.Repeat("1", 32)
	var items []agent.Item
	for i, name := range []string{"subagent.send", "subagent.list", "app.build"} {
		call := tool.Call{Step: i + 1, ToolCall: llm.ToolCall{Name: name, ID: "same", Arguments: `{"message":"PRIVATE"}`}}
		result := agent.ToolResult("same", i+1, toolresult.ToolCompleted, `{"id":"`+id+`","result":"PRIVATE"}`)
		if i == 0 {
			result.Effect = name + " PRIVATE"
		}
		if i == 2 {
			result = agent.ToolResult("same", 3, toolresult.ToolFailed, `{"build_id":"`+id+`","message":"PRIVATE"}`)
		}
		items = append(items, agent.Assistant("", call), result)
	}
	sqltest.Require(t, sqltest.RecordTrace(s, ctx, first, sqltest.RunFixture{Messages: items, Rounds: 3}))
	sqltest.Require(t, s.Finish(ctx, first, "已提交", ""))
	next := submit()
	actions, err := s.RecentActions(ctx, next)
	sqltest.Require(t, err)
	raw, _ := json.Marshal(actions)
	if len(actions) != 3 || actions[0].Tool != "app.build" || actions[0].Effect || actions[0].Status != "failed" || actions[0].ID != id || actions[1].Effect || !actions[2].Effect || actions[2].ID != id || strings.Contains(string(raw), "PRIVATE") {
		t.Fatal(string(raw))
	}
	sqltest.Require(t, s.Finish(ctx, next, "没有操作", ""))
	actions, err = s.RecentActions(ctx, submit())
	sqltest.Require(t, err)
	if len(actions) > 0 {
		t.Fatal(actions)
	}
}

func TestPreviousActionsReachChatAndOnlyRevisedAnswerIsDelivered(t *testing.T) {
	s, ctx := sqltest.Database(t)
	main, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	old, err := s.Submit(ctx, workdata.Submission{SessionID: main.ID, Text: "查一下进度"})
	sqltest.Require(t, err)
	old = sqltest.ClaimDelegationFixture(t, s, ctx, old.ID)
	const id = "0123456789abcdef0123456789abcdef"
	call := tool.Call{Step: 1, ToolCall: llm.ToolCall{Name: "subagent.list", ID: "check", Arguments: `{"id":"PRIVATE_ARGS"}`}}
	reply := agent.ToolResult("check", 1, toolresult.ToolCompleted, `{"id":"`+id+`","result":"PRIVATE_BODY"}`)
	sqltest.Require(t, sqltest.RecordTrace(s, ctx, old, sqltest.RunFixture{Messages: []agent.Item{agent.Assistant("", call), reply}, Rounds: 1}))
	const first = "已经重新提交成功。"
	const revised = "只查了进度，还没有追加。"
	sqltest.Require(t, s.Finish(ctx, old, first, ""))
	next, err := s.Submit(ctx, workdata.Submission{SessionID: main.ID, Text: "刚才做了吗"})
	sqltest.Require(t, err)
	var attempts atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Messages []struct{ Role, Content string }
		}
		if err := sqltest.DecodeModelFixture(r.Body, &q); err != nil {
			t.Error(err)
			http.Error(w, "invalid", 400)
			return
		}
		n := attempts.Add(1)
		var prev, action, user int
		for i, m := range q.Messages {
			if m.Role == "assistant" && m.Content == first && prev == 0 {
				prev = i + 1
			}
			if strings.Contains(m.Content, id) && strings.Contains(m.Content, "subagent.list") && strings.Contains(m.Content, `"effect":false`) {
				action = i + 1
			}
			if m.Content == next.Text {
				user = i + 1
			}
			if strings.Contains(m.Content, "PRIVATE_") {
				t.Error("工具隐私泄漏")
			}
		}
		if prev == 0 || action <= prev || user <= action {
			t.Errorf("上下文顺序错误 %d %d %d", prev, action, user)
		}
		if n == 1 {
			sqltest.WriteDynamicTaskModelResult(w, first)
			return
		}
		if n != 2 || len(q.Messages) == 0 || !strings.Contains(q.Messages[len(q.Messages)-1].Content, "重复") {
			t.Error("重答提示或次数错误")
		}
		sqltest.WriteDynamicTaskModelResult(w, revised)
	}))
	t.Cleanup(model.Close)
	sqltest.StartDynamicTaskWorker(t, ctx, s, model.URL)
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until); {
		work, err := s.WorkByID(ctx, main.ID, next.ID)
		sqltest.Require(t, err)
		if work.State == "failed" {
			t.Fatal(work.Error)
		}
		if work.State == "completed" {
			messages, err := s.Messages(ctx, main.ID, 20)
			sqltest.Require(t, err)
			if attempts.Load() != 2 || work.Result != revised || len(messages) != 4 || messages[3].Text != revised {
				t.Fatal("回复或投递次数错误", len(messages), attempts.Load())
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("主聊未完成")
}
