package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/skill"
	alarm "github.com/dearsprout/sprout/internal/features/alarms/contract"
	chatrole "github.com/dearsprout/sprout/internal/features/chat"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	role "github.com/dearsprout/sprout/internal/features/roles"
	roledata "github.com/dearsprout/sprout/internal/features/roles/contract"
	sched "github.com/dearsprout/sprout/internal/features/schedules/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	ext "github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

const alarmPhone = "a0b1c2d3-e4f5-4678-9012-abcdef123456"

func alarmTurn(t *testing.T, kind chat.SessionKind) (*sqlite.Store, work.Work) {
	t.Helper()
	s, ctx := sqltest.Database(t)
	_, err := s.RegisterIOSInstallation(ctx, alarmPhone, [32]byte{1}, alarm.Authorized)
	sqltest.Require(t, err)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	if kind == chat.SessionSideChat {
		session, err = s.CreateSession(ctx, chat.SessionInput{Kind: kind})
		sqltest.Require(t, err)
	}
	_, err = s.Submit(ctx, work.Submission{SessionID: session.ID, Text: "设置闹钟"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "test", time.Minute)
	sqltest.Require(t, err)
	return s, w
}

func alarmReceipt(t *testing.T, s *sqlite.Store, a alarm.Alarm, state alarm.State, fire time.Time) {
	t.Helper()
	_, err := s.ReceiptIOSAlarm(t.Context(), alarmPhone, a.CommandID, alarm.Receipt{Revision: a.Revision, State: state, ExpectedFireAt: fire})
	sqltest.Require(t, err)
}

func TestAlarmReferencesRequireCurrentConfirmation(t *testing.T) {
	s, w := alarmTurn(t, chat.SessionChat)
	ctx := t.Context()
	fire := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	create := func(key string) alarm.Alarm {
		t.Helper()
		a, err := s.CreateIOSAlarm(ctx, w, key, "出门", alarm.Schedule{Kind: "once", FireAt: fire})
		sqltest.Require(t, err)
		return a
	}
	create("submitted")
	for _, state := range []alarm.State{alarm.Received, alarm.AwaitingAuthorization, alarm.Unknown, alarm.Denied, alarm.Unsupported, alarm.Failed, alarm.Expired} {
		a := create(string(state))
		alarmReceipt(t, s, a, alarm.Received, time.Time{})
		if state != alarm.Received {
			alarmReceipt(t, s, a, state, time.Time{})
		}
	}
	for _, key := range []string{"cancelling", "cancelled"} {
		a := create(key)
		alarmReceipt(t, s, a, alarm.Received, time.Time{})
		alarmReceipt(t, s, a, alarm.Scheduled, fire)
		cancel, err := s.CancelIOSAlarm(ctx, w, "cancel-"+a.ID, a.ID, "")
		sqltest.Require(t, err)
		if key == "cancelled" {
			alarmReceipt(t, s, cancel, alarm.Received, time.Time{})
			alarmReceipt(t, s, cancel, alarm.Cancelled, time.Time{})
		}
	}
	elapsed := create("elapsed")
	alarmReceipt(t, s, elapsed, alarm.Received, time.Time{})
	alarmReceipt(t, s, elapsed, alarm.Scheduled, time.Now().Add(-time.Minute))
	sqltest.Require(t, s.Finish(ctx, w, "尚未设好。", ""))
	msgs, err := s.Messages(ctx, w.SessionID, 10)
	sqltest.Require(t, err)
	if len(msgs) != 2 || msgs[1].Text != "尚未设好。" || len(msgs[1].Cards) != 0 {
		t.Fatalf("unexpected cards: %+v", msgs)
	}
}

func TestAlarmReferencesOrderReplayAndQuotes(t *testing.T) {
	s, w := alarmTurn(t, chat.SessionSideChat)
	ctx := t.Context()
	d, capture := webDispatcher(t, s)
	reg := tools.New(s, nil, nil, nil, nil, nil)
	fire := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	var created []alarm.Alarm
	for i, args := range []string{
		fmt.Sprintf(`{"kind":"once","title":"喝水","fire_at":%q}`, fire.Format(time.RFC3339)),
		`{"kind":"weekly","title":"读书","hour":0,"minute":0,"weekdays":[1,7]}`,
		`{"kind":"timer","title":"拉伸","seconds":600}`,
		`{"kind":"timer","title":"拉伸","seconds":600}`,
		`{"kind":"timer","title":"第五个","seconds":600}`,
	} {
		call := tool.Call{ToolCall: llm.ToolCall{ID: fmt.Sprint(i), Name: "alarm.create", Arguments: args}, Step: i + 1}
		var a alarm.Alarm
		raw := sqltest.Invoke(reg, ctx, w, call)
		sqltest.Require(t, json.Unmarshal([]byte(raw), &a))
		if a.State != alarm.Submitted || sqltest.Invoke(reg, ctx, w, call) != raw {
			t.Fatal("create was not idempotent")
		}
		created = append(created, a)
	}
	for i := len(created) - 1; i >= 0; i-- {
		a := created[i]
		expected := fire
		if a.Schedule.Kind == "weekly" {
			expected = time.Time{}
		}
		alarmReceipt(t, s, a, alarm.Received, time.Time{})
		alarmReceipt(t, s, a, alarm.Scheduled, expected)
		alarmReceipt(t, s, a, alarm.Scheduled, expected)
	}
	const text = "都安排好了。"
	sqltest.Require(t, s.Finish(ctx, w, text, ""))
	if err := s.Finish(ctx, w, text, ""); err == nil {
		t.Fatal("reused finished lease")
	}
	msgs, err := s.Messages(ctx, w.SessionID, 10)
	sqltest.Require(t, err)
	if len(msgs) != 2+chat.MaxMessageCards || msgs[len(msgs)-1].Text != text || len(msgs[len(msgs)-1].Cards) != 0 {
		t.Fatalf("messages: %+v", msgs)
	}
	msg := msgs[1]
	for i, part := range msgs[1 : len(msgs)-1] {
		if len(part.Cards) != 1 || !part.DeliveryPart || part.Text != "" {
			t.Fatal(part)
		}
		r := part.Cards[0]
		if r.Kind != "alarm" || r.ID != created[i].ID || r.Title != created[i].Title || r.AlarmReference == nil || !reflect.DeepEqual(r.Schedule, created[i].Schedule) {
			t.Fatalf("card %d: %+v", i, r)
		}
		raw, err := json.Marshal(r)
		sqltest.Require(t, err)
		var fields map[string]json.RawMessage
		sqltest.Require(t, json.Unmarshal(raw, &fields))
		if i == 1 {
			if len(fields) != 4 || fields["expectedFireAt"] != nil {
				t.Fatal(string(raw))
			}
		} else if len(fields) != 5 || !r.ExpectedFireAt.Equal(fire) {
			t.Fatal(string(raw))
		}
	}
	api := server.New(s, server.Config{Models: []string{"fixture"}})
	sqltest.ReadMessageReplySSE(t, ctx, api, w.SessionID, msg)
	hits, err := s.SearchMessages(ctx, "拉伸", 10)
	sqltest.Require(t, err)
	if len(hits) != 2 || hits[0].MessageID == hits[1].MessageID {
		t.Fatal(hits)
	}
	for _, hit := range hits {
		if hit.Snippet != "[闹钟] 拉伸" || !(hit.MessageID == msgs[3].ID && reflect.DeepEqual(hit.Cards, msgs[3].Cards) || hit.MessageID == msgs[4].ID && reflect.DeepEqual(hit.Cards, msgs[4].Cards)) {
			t.Fatal(hit)
		}
	}
	sessions, err := s.Sessions(ctx, chat.SessionSideChat)
	sqltest.Require(t, err)
	if len(sessions) != 1 || sessions[0].LastMessage == nil || sessions[0].LastMessage.Text != text {
		t.Fatalf("reply preview: %+v", sessions)
	}
	found, err := d.DispatchOne(ctx, time.Now().Add(time.Second))
	sqltest.Require(t, err)
	if !found || len(capture.sent) != 1 || capture.sent[0].Alert.Body != text {
		t.Fatal("wrong notification preview")
	}
	_, err = s.Submit(ctx, work.Submission{SessionID: w.SessionID, Text: "取消第一个", ReplyTo: &chat.ReplyInput{MessageID: msg.ID}})
	sqltest.Require(t, err)
	next, err := s.Claim(ctx, "test", time.Minute)
	sqltest.Require(t, err)
	quote, body, err := s.MessageReplyContext(ctx, next)
	sqltest.Require(t, err)
	if body != "[闹钟] "+msg.Cards[0].Title || quote.Summary != body || !reflect.DeepEqual(quote.Alarms, msg.Cards) {
		t.Fatalf("quote: %s %+v", body, quote)
	}
	history, err := s.HistoryForWork(ctx, next, 10)
	sqltest.Require(t, err)
	input := work.ConversationHistory(history)
	if len(input) != len(msgs) || !strings.Contains(input[1].Text(), created[0].ID) || !strings.Contains(input[2].Text(), `"weekdays":[1,7]`) {
		t.Fatal("missing alarms in model history")
	}
	cancel, err := s.CancelIOSAlarm(ctx, next, "cancel", created[0].ID, "")
	sqltest.Require(t, err)
	alarmReceipt(t, s, cancel, alarm.Received, time.Time{})
	alarmReceipt(t, s, cancel, alarm.Cancelled, time.Time{})
	sqltest.Require(t, s.Finish(ctx, next, "已取消。", ""))
	after, err := s.Messages(ctx, w.SessionID, 10)
	sqltest.Require(t, err)
	if len(after) != len(msgs)+2 || !reflect.DeepEqual(after[1].Cards, msg.Cards) || len(after[len(after)-1].Cards) != 0 {
		t.Fatal("new turn changed or repeated an earlier alarm card")
	}
}

func TestAlarmReferenceWithoutText(t *testing.T) {
	s, w := alarmTurn(t, chat.SessionChat)
	ctx := t.Context()
	a, err := s.CreateIOSAlarm(ctx, w, "timer", "泡茶", alarm.Schedule{Kind: "timer", Seconds: 180})
	sqltest.Require(t, err)
	alarmReceipt(t, s, a, alarm.Received, time.Time{})
	alarmReceipt(t, s, a, alarm.Scheduled, time.Now().Add(3*time.Minute))
	sqltest.Require(t, s.Finish(ctx, w, "", ""))
	session, err := s.PrimarySession(ctx)
	sqltest.Require(t, err)
	hits, err := s.SearchMessages(ctx, "泡茶", 10)
	sqltest.Require(t, err)
	msgs, err := s.Messages(ctx, w.SessionID, 10)
	sqltest.Require(t, err)
	if len(msgs) != 2 || msgs[1].Text != "" || len(msgs[1].Cards) != 1 || session.LastMessage == nil || session.LastMessage.Text != "[闹钟] 泡茶" || len(hits) != 1 || hits[0].MessageID != msgs[1].ID {
		t.Fatalf("messages: %+v preview: %+v hits: %+v", msgs, session.LastMessage, hits)
	}
}

func TestScheduledAlarmReferenceAtDelivery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, err := s.RegisterIOSInstallation(ctx, alarmPhone, [32]byte{1}, alarm.Authorized)
	sqltest.Require(t, err)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	_, err = s.CreateTask(ctx, sched.Task{SessionID: session.ID, Mode: sched.TaskFollowup, Text: "设个十分钟倒计时", Due: time.Now()})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Tick(ctx, time.Now()))
	w, err := s.Claim(ctx, "test", time.Minute)
	sqltest.Require(t, err)
	a, err := s.CreateIOSAlarm(ctx, w, "timer", "出门", alarm.Schedule{Kind: "timer", Seconds: 600})
	sqltest.Require(t, err)
	sqltest.Require(t, s.FinishResearch(ctx, w, "出门倒计时。", ""))
	alarmReceipt(t, s, a, alarm.Received, time.Time{})
	alarmReceipt(t, s, a, alarm.Scheduled, time.Now().Add(10*time.Minute))
	for range 2 {
		sqltest.Require(t, s.Tick(ctx, time.Now().Add(time.Second)))
	}
	msgs, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(msgs) != 2 || msgs[1].Text != "出门倒计时。" || len(msgs[0].Cards) != 1 || msgs[0].Cards[0].ID != a.ID {
		t.Fatalf("scheduled delivery: %+v", msgs)
	}
}

func TestExternalAlarmReference(t *testing.T) {
	for _, runtime := range []string{"codex", "qoder", "antigravity"} {
		t.Run(runtime, func(t *testing.T) {
			s, w := alarmTurn(t, chat.SessionChat)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			r := roledata.Role{
				Work: w, Store: s, Log: s, Lease: time.Minute, Skills: &skill.Catalog{},
				Registry: tools.New(s, nil, nil, nil, nil, nil),
				Allowed:  func(_ context.Context, c tool.Call) bool { return c.Name == "alarm.create" },
				Input:    agent.RunInput{RunID: w.ID, Lease: job.Lease{JobID: w.ID, Owner: w.Owner, Generation: w.Generation}, Scope: agent.Scope{Principal: w.SessionID, Origin: w.Kind}},
				Agent:    agent.Agent{ID: "chat", Model: agent.Model{Runtime: runtime, Ref: "fixture"}, Tools: []string{"alarm.create"}, Budget: agent.Budget{MaxSteps: 8, MaxToolCalls: 2}},
			}
			role.Bind(&r, nil)
			sqltest.Require(t, chatrole.Chat(ctx, &r))
			listener, driver := &inputListener{}, &inputDriver{}
			driver.prompt = func(ctx context.Context, _ ext.Input, ch chan<- ext.Event) {
				out, err := listener.host.Call(ctx, "alarm.create", json.RawMessage(`{"kind":"timer","title":"喝水","seconds":120}`))
				var a alarm.Alarm
				if err != nil || out.IsError || json.Unmarshal([]byte(out.Text), &a) != nil || a.State != alarm.Submitted {
					t.Errorf("alarm.create: %v %s", err, out.Text)
					return
				}
				for _, receipt := range []alarm.Receipt{{Revision: a.Revision, State: alarm.Received}, {Revision: a.Revision, State: alarm.Scheduled, ExpectedFireAt: time.Now().Add(2 * time.Minute)}} {
					if _, err := s.ReceiptIOSAlarm(ctx, alarmPhone, a.CommandID, receipt); err != nil {
						t.Error(err)
						return
					}
				}
				ch <- ext.Event{Kind: ext.MessageDone, Text: "已安排。"}
				ch <- ext.Event{Kind: ext.TurnDone}
			}
			engine := ext.NewRunner(ext.Deps{Name: runtime, Server: listener, Driver: driver, Log: s, Tools: tool.NewExecutor(tool.NewRegistry(), sqlite.Receipts{Store: s})})
			_, err := engine.Run(ctx, &r.Agent, r.Input, r.Sink)
			sqltest.Require(t, err)
			msgs, err := s.Messages(ctx, w.SessionID, 10)
			sqltest.Require(t, err)
			if len(msgs) != 3 || msgs[2].Text != "已安排。" || len(msgs[1].Cards) != 1 || msgs[1].Cards[0].Kind != "alarm" {
				t.Fatalf("external reply: %+v", msgs)
			}
		})
	}
}
