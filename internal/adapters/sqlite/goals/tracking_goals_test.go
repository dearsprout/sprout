package goals_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestTrackingGoalSnapshot(t *testing.T) {
	s, ctx := sqltest.Database(t)
	owner, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Tracking owner"})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Another conversation"})
	sqltest.Require(t, err)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []struct{ Role, Content string } `json:"messages"`
			Tools    []json.RawMessage                `json:"tools"`
		}
		if err := sqltest.DecodeModelFixture(r.Body, &input); err != nil || len(input.Messages) == 0 {
			t.Errorf("invalid model request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if len(input.Tools) == 0 || strings.Contains(input.Messages[0].Content, "跟进决策助理") {
			for _, raw := range input.Tools {
				if !bytes.Contains(raw, []byte("alarm.")) {
					t.Error("non-device tool in scheduled control")
				}
			}
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"deliver\":false,\"reason\":\"No material change.\"}"}}]}`)
			return
		}
		if input.Messages[len(input.Messages)-1].Role == "tool" {
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Tracking saved."}}]}`)
			return
		}
		messages, _ := json.Marshal(input.Messages)
		tools, _ := json.Marshal(input.Tools)
		if !bytes.Contains(messages, []byte("## 助理事项")) || !bytes.Contains(tools, []byte("tracking.create")) || bytes.Contains(tools, []byte("goal.create")) {
			t.Error("chat needs resident tracking tools and current tracking guidance")
		}
		var latest string
		for _, m := range input.Messages {
			if m.Role == "user" {
				latest = m.Content
			}
		}
		if strings.Contains(latest, "Check my current tracking") && (!bytes.Contains(messages, []byte("currentTracking")) || !bytes.Contains(messages, []byte("current_state")) || !bytes.Contains(messages, []byte("2032-05-17T00:00:00Z"))) {
			t.Errorf("current tracking missing from next turn, role=%s", input.Messages[len(input.Messages)-1].Role)
		}
		args := `{"key":"parcel-arrival","body":"Check parcel delivery and report it.","title":"Parcel delivery","summary":"Waiting for the parcel","follow_up_at":"2032-05-17T08:00:00+08:00"}`
		fmt.Fprintf(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"track-parcel","type":"function","function":{"name":"tracking.create","arguments":%q}}]}}]}`, args)
	}))
	defer model.Close()
	api := httptest.NewServer(server.New(s, server.Config{Models: []string{"fixture"}}))
	defer api.Close()

	request := func(method, path string, input any, status int, result any) {
		t.Helper()
		var body io.Reader
		if input != nil {
			data, err := json.Marshal(input)
			sqltest.Require(t, err)
			body = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(ctx, method, api.URL+path, body)
		sqltest.Require(t, err)
		if input != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := api.Client().Do(req)
		sqltest.Require(t, err)
		defer res.Body.Close()
		if res.StatusCode != status {
			actual, _ := io.ReadAll(res.Body)
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.StatusCode, status, actual)
		}
		if result != nil {
			sqltest.Require(t, json.NewDecoder(res.Body).Decode(result))
		}
	}
	path := "/api/v1/sessions/" + owner.ID
	otherPath := "/api/v1/sessions/" + other.ID
	var ordinary goalsdata.Goal
	request("POST", path+"/goals", map[string]string{"body": "Read two chapters", "source": "assistant_tracking"}, 201, &ordinary)
	var followup schedulesdata.Task
	request("POST", "/api/v1/tasks", server.Task{SessionID: owner.ID, Mode: schedulesdata.TaskFollowup, Text: "Check the weather", Due: time.Now().Add(time.Hour)}, 201, &followup)
	request("POST", "/api/v1/tasks", server.Task{SessionID: owner.ID, Mode: schedulesdata.TaskReminder, Text: "Drink water", Due: time.Now().Add(time.Hour)}, 201, nil)
	var snapshot goalsdata.Snapshot
	request("GET", path+"/goals/snapshot", nil, 200, &snapshot)
	if len(snapshot.Goals) != 1 || snapshot.Goals[0].Source != goalsdata.UserGoal || snapshot.Tracking == nil || len(snapshot.Tracking) != 0 {
		t.Fatalf("normal goals and tasks leaked into tracking: %+v", snapshot)
	}

	runCtx, stop := context.WithCancel(ctx)
	finished := make(chan error, 1)
	sqltest.Require(t, s.RunTask(ctx, owner.ID, followup.ID, "tracking-negative-control"))
	queued, err := s.TaskRuns(ctx, owner.ID, followup.ID, "", 1)
	sqltest.Require(t, err)
	if len(queued) != 1 || queued[0].WorkID == "" {
		t.Fatalf("follow-up did not queue real research: %+v", queued)
	}
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, queued[0].WorkID))
	runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: model.URL, Model: "fixture"}, nil, nil, nil, nil)
	go func() { finished <- runtime.Run(runCtx) }()
	defer func() { stop(); sqltest.Require(t, <-finished) }()
	var followupRuns struct{ Runs []schedulesdata.TaskRun }
	for deadline := time.Now().Add(15 * time.Second); ; {
		request("GET", "/api/v1/tasks/"+followup.ID+"/runs?sessionId="+owner.ID, nil, 200, &followupRuns)
		if len(followupRuns.Runs) == 1 && followupRuns.Runs[0].State == "succeeded" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("follow-up negative control did not finish: %+v", followupRuns)
		}
		time.Sleep(25 * time.Millisecond)
	}
	request("GET", path+"/goals/snapshot", nil, 200, &snapshot)
	if len(snapshot.Tracking) != 0 {
		t.Fatalf("finished follow-up became an assistant tracking item: %+v", snapshot)
	}
	send := func(text string) {
		t.Helper()
		var work workdata.Work
		request("POST", path+"/messages", map[string]string{"text": text}, 202, &work)
		sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, work.ID))
		deadline := time.Now().Add(20 * time.Second)
		for work.State != "completed" && work.State != "failed" && time.Now().Before(deadline) {
			time.Sleep(25 * time.Millisecond)
			work, err = s.WorkByID(ctx, owner.ID, work.ID)
			sqltest.Require(t, err)
		}
		if work.State != "completed" {
			t.Fatalf("chat tracking did not finish: %+v", work)
		}
	}
	send("Track the parcel delivery")
	request("GET", path+"/goals/snapshot", nil, 200, &snapshot)
	if len(snapshot.Tracking) != 1 || len(snapshot.Goals) != 1 {
		t.Fatalf("expected both sources: %+v", snapshot)
	}
	item := snapshot.Tracking[0]
	if item.Source != goalsdata.AssistantTracking || item.TrackingKey != "parcel-arrival" || item.Title != "Parcel delivery" || item.Summary != "Waiting for the parcel" {
		t.Fatalf("wrong tracking metadata: %+v", item)
	}
	if item.SourceSessionID != owner.ID || item.FollowUpAt == nil || item.FollowUpAt.UTC().Format(time.RFC3339) != "2032-05-17T00:00:00Z" || item.AttentionKind != goalsdata.NoAttention || item.NextDueAt != nil {
		t.Fatal(item)
	}
	send("Check my current tracking")
	var legacy []goalsdata.Goal
	request("GET", path+"/goals", nil, 200, &legacy)
	if len(legacy) != 1 || legacy[0].ID != ordinary.ID {
		t.Fatalf("legacy endpoint mixed sources: %+v", legacy)
	}
	request("GET", otherPath+"/goals/snapshot", nil, 200, &snapshot)
	if snapshot.Goals == nil || snapshot.Tracking == nil || len(snapshot.Goals)+len(snapshot.Tracking) != 0 {
		t.Fatalf("another conversation has non-empty scope: %+v", snapshot)
	}
	request("GET", "/api/v1/sessions/missing-session/goals/snapshot", nil, 404, nil)
	request("GET", otherPath+"/goals/"+item.ID+"/entries", nil, 404, nil)
	completed := goalsdata.Completed
	change := goalsdata.Change{Revision: item.Revision, Status: &completed}
	request("PATCH", otherPath+"/goals/"+item.ID, change, 404, nil)
	var edited goalsdata.Goal
	request("PATCH", path+"/goals/"+item.ID, change, 200, &edited)
	if edited.FollowUpAt != nil {
		t.Fatal("completion retained a follow-up")
	}
	request("PATCH", path+"/goals/"+item.ID, change, 409, nil)
	send("Track the same parcel again")
	request("GET", path+"/goals/snapshot", nil, 200, &snapshot)
	if len(snapshot.Tracking) != 1 || snapshot.Tracking[0].ID != item.ID || snapshot.Tracking[0].Revision != edited.Revision || snapshot.Tracking[0].Status != goalsdata.Completed {
		t.Fatalf("replaying creation duplicated or reopened a completed item: %+v", snapshot)
	}
	active := goalsdata.Active
	request("PATCH", path+"/goals/"+item.ID, goalsdata.Change{Revision: edited.Revision, Status: &active}, 200, &edited)
	request("GET", path+"/goals/snapshot", nil, 200, &snapshot)
	if edited.Source != goalsdata.AssistantTracking || edited.Status != active || len(snapshot.Tracking) != 1 || snapshot.Tracking[0].Revision != edited.Revision {
		t.Fatalf("source or revision changed on restore: updated=%+v snapshot=%+v", edited, snapshot)
	}
	initialEntries, err := s.GoalEntries(ctx, owner.ID, item.ID, nil)
	sqltest.Require(t, err)
	if len(initialEntries) != 1 || initialEntries[0].Kind != goalsdata.Created {
		t.Fatalf("duplicate initial activity: %+v", initialEntries)
	}

	streamCtx, closeStream := context.WithTimeout(ctx, 8*time.Second)
	defer closeStream()
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, api.URL+path+"/events", nil)
	sqltest.Require(t, err)
	req.Header.Set("Last-Event-ID", "0")
	res, err := api.Client().Do(req)
	sqltest.Require(t, err)
	defer res.Body.Close()
	want := []string{"created", "updated", "updated"}
	stored, err := s.Events(ctx, owner.ID, 0, 100)
	sqltest.Require(t, err)
	lastSeq := stored[len(stored)-1].Seq
	var changes []string
	scanner := bufio.NewScanner(res.Body)
	for scanner.Scan() {
		raw, ok := strings.CutPrefix(scanner.Text(), "data: ")
		if !ok {
			continue
		}
		var event chatdata.Event
		sqltest.Require(t, json.Unmarshal([]byte(raw), &event))
		if event.Type == "goal.updated" {
			var update struct{ GoalID, Change string }
			sqltest.Require(t, json.Unmarshal(event.Data, &update))
			if update.GoalID == item.ID {
				changes = append(changes, update.Change)
			}
		}
		if event.Seq == lastSeq {
			break
		}
	}
	sqltest.Require(t, scanner.Err())
	if res.StatusCode != 200 || strings.Join(changes, ",") != strings.Join(want, ",") {
		t.Fatalf("reconnect replay did not carry exactly the committed changes: %v", changes)
	}
}
