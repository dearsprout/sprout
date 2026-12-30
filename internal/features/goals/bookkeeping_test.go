package goals

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	data "github.com/dearsprout/sprout/internal/features/goals/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

type ledgerFixture struct {
	ledger    data.Ledger
	posts     []data.Posting
	committed bool
}

func (f *ledgerFixture) LoadBookkeeping(context.Context, workdata.Work, time.Time) (data.Ledger, error) {
	return f.ledger, nil
}
func (f *ledgerFixture) CommitBookkeeping(_ context.Context, _ workdata.Work, _ data.Ledger, posts []data.Posting) error {
	f.posts = posts
	f.committed = true
	return nil
}
func (f *ledgerFixture) run(t *testing.T, answer func(string, string) string) {
	t.Helper()
	b := Bookkeeper{Store: f, Observe: func(_ context.Context, system string, input any) (json.RawMessage, error) {
		for _, step := range []string{"reconcile", "group", "evaluate", "pulse"} {
			if strings.HasSuffix(system, promptdata.Block("goals/"+step)) {
				raw, err := json.Marshal(input)
				if err != nil {
					t.Fatal(err)
				}
				return json.RawMessage(answer(step, string(raw))), nil
			}
		}
		t.Fatal("unknown prompt")
		return nil, nil
	}}
	if err := b.Execute(t.Context(), workdata.Work{}); err != nil || !f.committed {
		t.Fatalf("commit=%t err=%v", f.committed, err)
	}
}

func TestBookkeepingCoalescesKeysAndIsolatesInvalidOperations(t *testing.T) {
	f := ledgerFixture{ledger: data.Ledger{SessionID: "s", ObservedAt: time.Now(), Messages: []data.Statement{
		{ID: "m", Seq: 1, Role: "user", Text: "周五聚餐，订了四人桌。另有快递。我要省钱。"},
	}, Inventory: []data.Record{{Goal: data.Goal{Source: data.UserGoal, ID: "u", Title: "省钱", Body: "控制开销", Revision: 1, Status: data.Active}}}}}
	calls := 0
	f.run(t, func(step, input string) string {
		switch step {
		case "reconcile":
			return `{"candidates":[
   {"fact":"聚餐","evidence":[{"messageId":"m","quote":"周五聚餐"}]},
   {"fact":"人数","evidence":[{"messageId":"m","quote":"订了四人桌"}]},
   {"fact":"快递","evidence":[{"messageId":"m","quote":"另有快递"}]},
   {"fact":"目标","evidence":[{"messageId":"m","quote":"我要省钱"}]}]}`
		case "group":
			return `{"groups":[
   {"trackingKey":"meal","title":"聚餐","indexes":[0]},
   {"trackingKey":"meal","title":"预订","indexes":[1]},
   {"trackingKey":"parcel","title":"快递","indexes":[2]},
   {"goalId":"u","indexes":[3]},{"trackingKey":"save","title":"省钱","indexes":[3]}]}`
		case "evaluate":
			calls++
			if strings.Contains(input, `"trackingKey":"parcel"`) {
				return `{"summary":"用户没有说过","body":"快递","activities":[{"body":"签收","evidence":[{"messageId":"m","quote":"签收"}]}]}`
			}
			if !strings.Contains(input, "订了四人桌") || !strings.Contains(input, "周五聚餐") {
				t.Fatal(input)
			}
			return `{"summary":"已订四人桌","body":"周五聚餐","activities":[
    {"body":"四人桌","evidence":[{"messageId":"m","quote":"订了四人桌"}]},
    {"body":"定在周五","evidence":[{"messageId":"m","quote":"周五聚餐"}]}]}`
		case "pulse":
			return `{"reviews":[{"id":"u","summary":"待确认月预算","status":"completed","title":"改名","attentionKind":"user_action_required","nextDueAt":"2030-03-01T00:00:00Z"}]}`
		}
		panic(step)
	})
	if calls != 2 || len(f.posts) != 2 {
		t.Fatalf("%d evaluations: %+v", calls, f.posts)
	}
	op := f.posts[0]
	if op.After.ID != data.TrackingID("meal") || len(op.Activities) != 2 || op.Activities[0].Body != "定在周五" {
		t.Fatalf("operations not merged in order: %+v", op)
	}
	user := f.posts[1]
	original := f.ledger.Inventory[0].Goal
	original.Summary = "待确认月预算"
	if user.After != original || len(user.Activities) > 0 {
		t.Fatalf("changed user goal: %+v", user)
	}
}

func TestBookkeepingChitchatAndLaterCorrection(t *testing.T) {
	for _, correction := range []bool{false, true} {
		f := ledgerFixture{ledger: data.Ledger{Messages: []data.Statement{{Seq: 1, ID: "m", Role: "user", Text: "明天聚餐"}}}}
		if correction {
			for range 11 {
				f.ledger.Messages = append(f.ledger.Messages, data.Statement{Role: "assistant", Text: "好的"})
			}
			f.ledger.Messages = append(f.ledger.Messages, data.Statement{Seq: 13, Role: "user", ID: "n", Text: "聚餐说错了，已经结束了"})
		} else {
			f.ledger.Messages[0].Text = "你好，今天过得怎么样"
		}
		calls := 0
		f.run(t, func(step, input string) string {
			calls++
			if step != "reconcile" {
				t.Fatal(step)
			}
			if correction && calls == 1 {
				return `{"candidates":[{"fact":"聚餐","evidence":[{"messageId":"m","quote":"明天聚餐"}]}]}`
			}
			if correction && !strings.Contains(input, `"previous":[{"fact":"聚餐"`) {
				t.Fatal(input)
			}
			return `{"candidates":[]}`
		})
		if len(f.posts) > 0 || correction != (calls == 2) {
			t.Fatalf("%d calls and %d writes", calls, len(f.posts))
		}
	}
}

func TestBookkeepingEvidenceAndClosure(t *testing.T) {
	m := []data.Statement{{Seq: 1, ID: "m", Role: "user", Text: "到站了，等车，等车"}, {Seq: 2, ID: "a", Role: "assistant", Text: "已完成"}}
	c := data.Citation{MessageID: "m", Quote: "到站了"}
	for _, claims := range [][]data.Citation{
		{{MessageID: "a", Quote: "已完成"}}, {{MessageID: "m", Quote: "等车"}}, {c, {MessageID: "m", Quote: "到站"}}, {{MessageID: "m", Quote: " 到站了"}},
	} {
		if _, ok := allocate(m, claims); ok {
			t.Fatal(claims)
		}
	}
	l := data.Ledger{Messages: m}
	if validTransition(l, []data.Activity{{Evidence: []data.Citation{c}}}, decision{Status: data.Completed}) {
		t.Fatal("inferred closure from silence")
	}
	r := data.Record{Goal: data.Goal{ID: "g", Source: data.AssistantTracking, Status: data.Active, Revision: 1, TrackingKey: "station"}}
	l.Inventory = []data.Record{r}
	candidates := []candidate{{Fact: "到站", Evidence: []data.Citation{c}}}
	groups := groupCandidates(l, candidates, []assignment{{TrackingKey: "station", Indexes: []int{0}}, {GoalID: "g", Indexes: []int{0}}})
	if len(groups) != 1 || groups[0].record.ID != "g" || len(groups[0].candidates) != 1 {
		t.Fatal(groups)
	}
	l.Claims = []data.Citation{c}
	if _, ok := validatedActivities(l, groups[0], []data.Activity{{Body: "已到站", Evidence: []data.Citation{c}}}); ok {
		t.Fatal("reused historical evidence")
	}
	if groups := groupCandidates(l, candidates, []assignment{{GoalID: "g", Indexes: []int{0}}, {Title: "车站", TrackingKey: "second", Indexes: []int{0}}}); len(groups) != 0 {
		t.Fatal("shared span assigned to two responsibilities")
	}
}

func TestPausedTrackingCanCloseOnExplicitEvidence(t *testing.T) {
	for status, quote := range map[string]string{data.Completed: "整件事都办完了", data.Archived: "取消这次聚餐"} {
		t.Run(status, func(t *testing.T) {
			now := time.Now()
			later := now.Add(time.Hour)
			c := data.Citation{MessageID: "m", Quote: quote}
			record := data.Record{Goal: data.Goal{ID: "paused", Revision: 2, Source: data.AssistantTracking, Status: data.Paused, AttentionKind: data.ActionRequired, FollowUpAt: &later, NextDueAt: &later}}
			ledger := data.Ledger{ObservedAt: now, Messages: []data.Statement{{ID: "m", Role: "user", Text: quote, Seq: 1}}, Inventory: []data.Record{record}}
			group := groupCandidates(ledger, []candidate{{Fact: quote, Evidence: []data.Citation{c}}}, []assignment{{GoalID: record.ID, Indexes: []int{0}}})
			if len(group) != 1 {
				t.Fatal(group)
			}
			b := Bookkeeper{Observe: func(context.Context, string, any) (json.RawMessage, error) {
				return json.Marshal(decision{Summary: quote, Status: status, StatusEvidence: &c, Activities: []data.Activity{{Body: quote, Evidence: []data.Citation{c}}}})
			}}
			p, ok, err := b.evaluate(t.Context(), ledger, group[0])
			if err != nil || !ok || p.After.Status != status || p.After.AttentionKind != data.NoAttention || p.After.NextDueAt != nil || p.After.FollowUpAt != nil || p.Before.FollowUpAt == nil {
				t.Fatalf("closure %+v ok=%t err=%v", p, ok, err)
			}
		})
	}
}
