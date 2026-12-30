package voice_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/realtime"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	sched "github.com/dearsprout/sprout/internal/features/schedules/contract"
	product "github.com/dearsprout/sprout/internal/features/voice"
	v "github.com/dearsprout/sprout/internal/features/voice/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
)

func TestDeviceRoleBoundary(t *testing.T) {
	s, ctx, w := incomingWork(t)
	r := tools.New(s, nil, nil, nil, nil, nil, tools.WithDeviceActions(&product.IncomingCalls{Store: s}, nil))
	check := func(w work.Work, want bool) {
		t.Helper()
		names := map[string]bool{}
		for _, sp := range r.DeferredSpecs(ctx, w, nil) {
			names[sp.Name] = true
		}
		for _, n := range []string{"voice.call_user", "alarm.create", "alarm.list", "alarm.cancel"} {
			if names[n] != want {
				t.Fatalf("role %s/%s %s available=%v", w.Kind, w.SessionKind, n, names[n])
			}
		}
		if w.Kind == "research" && names["process.exec"] {
			t.Error("background exec exposed")
		}
	}
	check(w, true)
	w.SessionKind = "side_chat"
	check(w, true)
	for _, k := range []string{"feed", "ideas", "mailbox", "subagent", "app_task", "research", "publication"} {
		w.Kind = k
		check(w, false)
	}
	w.Kind = "research"
	w.Scheduled = true
	w.ScheduledFollowup = true
	check(w, false)
	w.UserScheduledTask = true
	check(w, true)
	w.ScheduledPublicResearch = true
	check(w, false)
	w.ScheduledPublicResearch = false
	w.SessionKind = "app"
	check(w, false)
}

func TestDeviceRuntimePromptsAndSingleResult(t *testing.T) {
	for _, scheduled := range []bool{false, true} {
		t.Run(fmt.Sprintf("scheduled=%v", scheduled), func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			chat, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			const ask = "打电话给我，说八点出发"
			if scheduled {
				_, err = s.CreateTask(ctx, sched.Task{SessionID: chat.ID, Mode: sched.TaskFollowup, Text: ask, Due: time.Now()})
				sqltest.Require(t, err)
				sqltest.Require(t, s.Tick(ctx, time.Now()))
			} else {
				_, err = s.Submit(ctx, work.Submission{SessionID: chat.ID, Text: ask})
				sqltest.Require(t, err)
			}
			fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var input struct {
					Tools    []struct{ Function struct{ Name string } }
					Messages []struct{ Role, Content string }
				}
				if sqltest.DecodeModelFixture(r.Body, &input) != nil || len(input.Messages) == 0 {
					http.Error(w, "bad fixture", 400)
					return
				}
				var names []string
				for _, tool := range input.Tools {
					names = append(names, tool.Function.Name)
				}
				system := input.Messages[0].Content
				if !slices.Contains(names, "voice.call_user") || !slices.Contains(names, "alarm.create") || !strings.Contains(system, "voice.call_user") || !strings.Contains(system, "alarm.create") {
					t.Errorf("device routing missing %v voice=%v alarm=%v", names, strings.Contains(system, "voice.call_user"), strings.Contains(system, "alarm.create"))
				}
				if scheduled {
					if slices.Contains(names, "process.exec") || !strings.Contains(system, "任务正文明确要求打电话") {
						t.Error("invalid scheduled permissions")
					}
				} else if !strings.Contains(system, "倒计时") || !strings.Contains(system, "mode=followup") {
					t.Error("missing explicit routing")
				}
				last := input.Messages[len(input.Messages)-1]
				if last.Role != "tool" {
					sqltest.WriteToolCall(w, "phone", "voice.call_user", `{"reason":"日程","content":"八点出发"}`)
					return
				}
				if !strings.Contains(last.Content, "unreachable") || !strings.Contains(last.Content, "八点出发") {
					t.Errorf("missing outcome: %s", last.Content)
				}
				text := "电话未能送达。八点出发"
				if scheduled {
					text = `{"deliver":false,"reason":"无需重复通知"}`
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": text}}}})
			}))
			defer fixture.Close()
			calls := &product.IncomingCalls{Store: s, Calls: realtime.NewManager(ctx, &realtime.RealtimeProvider{}, nil, nil)}
			worker := sqltest.NewRuntime(s, inference.Config{Endpoint: fixture.URL, Model: "fixture"}, nil, nil, nil, nil, tools.WithDeviceActions(calls, nil))
			done := make(chan error, 1)
			run, stop := context.WithCancel(ctx)
			go func() { done <- worker.Run(run) }()
			defer func() { stop(); sqltest.Require(t, <-done) }()
			for {
				var terminal bool
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM work_items WHERE session_id=? AND phase='terminal' AND kind IN ('research','chat'))`, chat.ID).Scan(&terminal))
				if terminal {
					break
				}
				time.Sleep(25 * time.Millisecond)
			}
			sqltest.Require(t, s.Tick(ctx, time.Now()))
			items, err := s.Messages(ctx, chat.ID, 20)
			sqltest.Require(t, err)
			count := 0
			for _, it := range items {
				if it.Role == "assistant" && strings.Contains(it.Text, "八点出发") {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("result messages %d, total %d", count, len(items))
			}
		})
	}
}

func TestIncomingEmptyChatFallback(t *testing.T) {
	s, ctx, w := incomingWork(t)
	_, _, err := s.OfferIncoming(ctx, w, "key", v.Opening{Reason: "日程", Content: "八点出发"}, v.Missed)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Finish(ctx, w, "", ""))
	msgs, err := s.Messages(ctx, w.SessionID, 10)
	sqltest.Require(t, err)
	if len(msgs) != 2 || msgs[1].Text != "电话没接通。八点出发" {
		t.Fatal(msgs)
	}
}
