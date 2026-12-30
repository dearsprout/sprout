package goals_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestGoalSubgoalConversation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	side, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "旁聊"})
	sqltest.Require(t, err)
	const parentID = "same-parent"
	const realParent = "旁聊中的原始阅读计划"
	_, err = s.CreateGoal(ctx, side.ID, goalsdata.Creation{ID: parentID, Body: realParent})
	sqltest.Require(t, err)
	_, err = s.CreateGoal(ctx, primary.ID, goalsdata.Creation{ID: parentID, Body: "同 ID 的主聊记录"})
	sqltest.Require(t, err)
	api := server.New(s, server.Config{Models: []string{"scope-fixture"}})
	path := "/api/v1/sessions/" + primary.ID + "/messages"
	ref := workdata.GoalReference{SessionID: side.ID, GoalID: parentID}
	request := func(fields map[string]any, expected int) workdata.Work {
		t.Helper()
		data, err := json.Marshal(fields)
		sqltest.Require(t, err)
		response := sqltest.ReadingRequest(ctx, api, http.MethodPost, path, string(data))
		if response.Code != expected {
			t.Fatalf("submission returned %d, want %d: %s", response.Code, expected, response.Body)
		}
		var work workdata.Work
		if expected == http.StatusAccepted {
			sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), &work))
		}
		return work
	}
	submission := map[string]any{"id": recorderr.NewID(), "text": "在父计划下加上每周读一本", "goalIntent": workdata.GoalIntentAddSubgoal}
	request(submission, http.StatusBadRequest)
	submission["goalReference"] = workdata.GoalReference{SessionID: side.ID, GoalID: "missing"}
	request(submission, http.StatusNotFound)
	submission["goalReference"] = ref
	submission["goalIntent"] = "unsupported"
	request(submission, http.StatusBadRequest)
	submission["goalIntent"] = workdata.GoalIntentAddSubgoal
	accepted := request(submission, http.StatusAccepted)
	replayed := request(submission, http.StatusAccepted)
	if accepted.ID == "" || accepted.ID != replayed.ID || replayed.GoalIntent != workdata.GoalIntentAddSubgoal ||
		replayed.GoalReference != ref {
		t.Fatalf("explicit intent not persisted in the admission receipt: %+v %+v", accepted, replayed)
	}
	delete(submission, "goalIntent")
	request(submission, http.StatusConflict)

	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []struct {
				Role, Content string
				ToolCallID    string `json:"tool_call_id"`
			}
			Tools []struct {
				Function struct {
					Name       string
					Parameters struct {
						Properties map[string]any
					}
				}
			}
		}
		if err := sqltest.DecodeModelFixture(r.Body, &input); err != nil || len(input.Messages) == 0 {
			t.Errorf("invalid model request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		last := input.Messages[len(input.Messages)-1]
		if last.Role == "user" {
			if !strings.Contains(last.Content, realParent) || strings.Contains(last.Content, "同 ID 的主聊记录") || !strings.Contains(last.Content, "Use goal.add_subgoal") {
				t.Errorf("model did not read real parent: %s", last.Content)
			}
			var names []string
			for _, entry := range input.Tools {
				names = append(names, entry.Function.Name)
			}
			sqltest.WriteNamespaceLoad(t, w, names, "load-goals", "goal")
			return
		}
		found := false
		for _, entry := range input.Tools {
			name := entry.Function.Name
			if name == "goal.create" || name == "tracking.create" {
				t.Errorf("an intent work exposed a regular root creation tool: %s", name)
			}
			if name == "goal.add_subgoal" {
				found = len(entry.Function.Parameters.Properties) == 4 && entry.Function.Parameters.Properties["body"] != nil
			}
		}
		if !found {
			t.Error("bound subgoal tool schema was not offered")
		}
		if last.ToolCallID == "load-goals" {
			if got := discovery.LoadedToolNamespaces(last.Content); len(got) != 1 || got[0] != "goal" {
				t.Errorf("goal namespace not loaded: %s", last.Content)
			}

			const args = `{"body":"每周读一本","title":"每周阅读","summary":"建立稳定频率"}`
			fmt.Fprintf(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"goal-one","type":"function","function":{"name":"goal.add_subgoal","arguments":%q}}]}}]}`, args)
			return
		}
		var child goalsdata.Goal
		if err := json.Unmarshal([]byte(last.Content), &child); err != nil || last.Role != "tool" ||
			child.ParentGoalID != parentID || child.Title != "每周阅读" {
			t.Errorf("model tool did not return the saved child: %s (%v)", last.Content, err)
		}
		sqltest.WriteDynamicTaskModelResult(w, "已保存阅读子目标。")
	}))
	t.Cleanup(model.Close)
	sqltest.StartDynamicTaskWorker(t, ctx, s, model.URL)
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		work, err := s.WorkByID(ctx, primary.ID, accepted.ID)
		sqltest.Require(t, err)
		if work.State == "completed" {
			break
		}
		if work.State == "failed" || time.Now().After(deadline) {
			t.Fatalf("subgoal work did not complete: %+v", work)
		}
	}
	main, err := s.Goals(ctx, primary.ID)
	sqltest.Require(t, err)
	sideGoals, err := s.Goals(ctx, side.ID)
	sqltest.Require(t, err)
	if len(main) != 1 || main[0].ParentGoalID != "" || main[0].Revision != 1 || len(sideGoals) != 2 {
		t.Fatalf("child affected the submitting conversation or was duplicated: main=%+v side=%+v", main, sideGoals)
	}
	for _, goal := range sideGoals {
		if goal.ID == parentID {
			if goal.Revision != 2 {
				t.Fatalf("parent revision changed independently of its child: %+v", goal)
			}
		} else if goal.ParentGoalID != parentID || goal.Title != "每周阅读" || goal.Source != goalsdata.UserGoal {
			t.Fatalf("child lost identity or source: %+v", goal)
		}
	}
	history, err := s.Messages(ctx, primary.ID, 10)
	sqltest.Require(t, err)
	if len(history) != 2 || len(history[0].Cards) != 1 || history[0].Cards[0].SessionID != side.ID {
		t.Fatalf("chat acknowledgement lost its independent goal card: %+v", history)
	}
}

func TestGoalSubgoalRechecksPersistedWorkAndLease(t *testing.T) {
	s, ctx := sqltest.Database(t)
	main, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	side, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "追踪来源"})
	sqltest.Require(t, err)
	parent, err := s.CreateTrackingGoal(ctx, side.ID, goalsdata.Creation{Body: "已绑定原始追踪"}, "subgoal-binding")
	sqltest.Require(t, err)
	key := workdata.GoalReference{SessionID: side.ID, GoalID: parent.ID}
	creation := goalsdata.Creation{Body: "一条可重试的子目标"}
	intent := workdata.Submission{ID: recorderr.NewID(), SessionID: main.ID, Kind: "chat", Text: "添加本周子目标",
		GoalReference: key, GoalIntent: workdata.GoalIntentAddSubgoal}
	disallowed := intent
	disallowed.Scheduled = true
	if _, err := s.Submit(ctx, disallowed); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("scheduled intent was admitted: %v", err)
	}
	_, err = s.Submit(ctx, intent)
	sqltest.Require(t, err)
	claimed, err := s.Claim(ctx, "intent-fixture", time.Minute)
	sqltest.Require(t, err)
	if claimed.ID != intent.ID {
		t.Fatalf("fixture did not claim its intended work: %+v", claimed)
	}
	stale := claimed
	stale.Generation++
	if _, err := s.AddGoalSubgoal(ctx, stale, creation); !errors.Is(err, job.ErrLease) {
		t.Fatalf("an invalid generation reached the write: %v", err)
	}
	fakeParent := creation
	fakeParent.ParentGoalID = "other"
	if _, err := s.AddGoalSubgoal(ctx, claimed, fakeParent); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("caller changed the accepted parent: %v", err)
	}
	forged := claimed
	forged.GoalReference = workdata.GoalReference{SessionID: main.ID, GoalID: "incorrect"}
	item, err := s.AddGoalSubgoal(ctx, forged, creation)
	sqltest.Require(t, err)
	replayed, err := s.AddGoalSubgoal(ctx, claimed, creation)
	sqltest.Require(t, err)
	if item.ID == "" || item.ParentGoalID != parent.ID || item.Source != goalsdata.AssistantTracking || !reflect.DeepEqual(item, replayed) {
		t.Fatalf("bound work retry changed identity or source: %+v %+v", item, replayed)
	}
	changed := creation
	changed.Body = "同一工作不同内容"
	if _, err := s.AddGoalSubgoal(ctx, claimed, changed); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("reused work changed its child: %v", err)
	}
	sqltest.Require(t, s.Finish(ctx, claimed, "保存", ""))

	later := intent
	later.ID = recorderr.NewID()
	_, err = s.Submit(ctx, later)
	sqltest.Require(t, err)
	claimed, err = s.Claim(ctx, "intent-fixture", time.Minute)
	sqltest.Require(t, err)
	revised, err := s.Goal(ctx, side.ID, parent.ID)
	sqltest.Require(t, err)
	sqltest.Require(t, s.DeleteGoal(ctx, side.ID, parent.ID, revised.Revision))
	if _, err := s.AddGoalSubgoal(ctx, claimed, creation); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("deleted parent admitted a late subgoal: %v", err)
	}
	retry, err := s.Submit(ctx, later)
	sqltest.Require(t, err)
	if retry.ID != claimed.ID || retry.GoalReference != key {
		t.Fatalf("accepted work was lost when its source disappeared: %+v", retry)
	}
	remaining, err := s.TrackingGoals(ctx, side.ID)
	sqltest.Require(t, err)
	if len(remaining) != 0 {
		t.Fatalf("late write revived the deleted branch: %+v", remaining)
	}
	sqltest.Require(t, s.Finish(ctx, claimed, "父目标已删除", ""))

	ordinary, err := s.Submit(ctx, workdata.Submission{SessionID: main.ID, Text: "普通聊天"})
	sqltest.Require(t, err)
	claimed, err = s.Claim(ctx, "intent-fixture", time.Minute)
	sqltest.Require(t, err)
	if claimed.ID != ordinary.ID {
		t.Fatalf("fixture claimed the wrong ordinary work: %+v", claimed)
	}
	claimed.GoalIntent, claimed.GoalReference = workdata.GoalIntentAddSubgoal, key
	if _, err := s.AddGoalSubgoal(ctx, claimed, creation); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("caller granted an ordinary work an intent: %v", err)
	}
}
