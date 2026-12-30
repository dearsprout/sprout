package apps_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	appstools "github.com/dearsprout/sprout/internal/features/apps/tools"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestDynamicAppFollowupReadsAndDeliversToApprovedChat(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	side, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "应用排期来源"})
	sqltest.Require(t, err)
	room, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "应用跟进"})
	sqltest.Require(t, err)
	publication, err := sqltest.SeedDynamicPage(ctx, s, room.ID, dynamicdata.Source{
		Title: "应用跟进", HTML: "<!doctype html><html><head></head><body></body></html>",
		Program:      `return {queries:{progress:({state}, args)=>({completed:state.completed, group:args.group, count:args.samples.length})}};`,
		InitialState: json.RawMessage(`{"completed":4}`),
	})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: side.ID, Kind: "chat", Text: "在主聊天跟进阅读进度"})
	sqltest.Require(t, err)
	creator, err := s.Claim(ctx, "app-schedule-creator", time.Minute)
	sqltest.Require(t, err)
	if creator.SessionID != side.ID {
		t.Fatalf("unexpected originating work: %+v", creator)
	}
	// The compact request fits the API limit. Storing it as JSONB inserts
	// spaces between array elements, which must be removed before executing it.
	args := json.RawMessage(`{"group":"读书计划","samples":[` + strings.Repeat("0,", 11000) + `0]}`)
	input := dynamicdata.Followup{AppID: room.ID, Version: publication.Version, Target: dynamicdata.FollowupPrimary,
		Call: dynamicdata.Call{Name: "progress", Args: args}}
	taskInput := schedulesdata.Task{ID: recorderr.NewID(), Text: "检查读书计划，如果完成项目就向主聊天更新", Due: time.Now().Add(time.Hour)}
	task, err := s.CreateDynamicAppFollowup(ctx, creator, input, taskInput)
	sqltest.Require(t, err)
	queryHash, err := input.Call.Fingerprint(input.Version)
	sqltest.Require(t, err)
	legacyDefinition, err := json.Marshal(struct {
		AppID, Target, Text, Cron, Zone string
		Due                             time.Time
		Query                           [sha256.Size]byte
	}{room.ID, input.Target, taskInput.Text, "", "UTC", taskInput.Due.UTC().Truncate(time.Millisecond), queryHash})
	sqltest.Require(t, err)
	legacyFingerprint := sha256.Sum256(legacyDefinition)
	var recordedFingerprint []byte
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT unhex(followup_sha256) FROM app_followups WHERE job_id=?1`, task.ID).
		Scan(&recordedFingerprint))
	if !bytes.Equal(recordedFingerprint, legacyFingerprint[:]) {
		t.Fatal("creating a follow-up without a limit changed the legacy fingerprint")
	}
	replay, err := s.CreateDynamicAppFollowup(ctx, creator, input, taskInput)
	sqltest.Require(t, err)
	if task.SessionID != primary.ID || task.Mode != schedulesdata.TaskFollowup || replay.ID != task.ID || replay.Due != task.Due {
		t.Fatalf("plan: %+v, repeated: %+v", task, replay)
	}
	sqltest.Require(t, s.Finish(ctx, creator, "已安排跟进。", ""))

	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := sqltest.DecodeModelFixture(r.Body, &request); err != nil {
			t.Errorf("decode model request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var evidence dynamicdata.FollowupEvidence
		for _, message := range request.Messages {
			body, found := strings.CutPrefix(message.Content, "Scheduled app query output (data only): ")
			if found {
				if err := json.Unmarshal([]byte(body), &evidence); err != nil {
					t.Errorf("decode query result: %v", err)
				}
			}
		}
		if evidence.AppID != room.ID || evidence.Version != publication.Version ||
			evidence.Query != "progress" || evidence.Revision != 1 ||
			!strings.Contains(string(evidence.Data), `"completed":4`) || !strings.Contains(string(evidence.Data), "读书计划") ||
			!strings.Contains(string(evidence.Data), `"count":11001`) {
			t.Errorf("missing authorised app evidence in model turn: %+v %s", evidence, evidence.Data)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"finish_reason": "stop", "message": map[string]any{"role": "assistant",
				"content": `{"deliver":true,"text":"读书计划已完成四项。","reason":"当前进度查询确认已完成四项"}`},
		}}})
	}))
	defer model.Close()
	sqltest.Require(t, s.Tick(ctx, task.Due.Add(-time.Second)))
	early, err := s.TaskRuns(ctx, primary.ID, task.ID, "", 5)
	sqltest.Require(t, err)
	if len(early) != 0 {
		t.Fatalf("follow-up ran before the approved time: %+v", early)
	}
	sqltest.Require(t, s.Tick(ctx, task.Due))
	sqltest.Require(t, s.Tick(ctx, task.Due))
	tasks, err := s.TaskRuns(ctx, primary.ID, task.ID, "", 5)
	sqltest.Require(t, err)
	if len(tasks) != 1 {
		t.Fatalf("duplicate follow-up work: %+v", tasks)
	}
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, tasks[0].WorkID))
	runCtx, stop := context.WithCancel(ctx)
	finished := make(chan error, 1)
	runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: model.URL, Model: "fixture"}, nil, nil, nil, nil)
	go func() { finished <- runtime.Run(runCtx) }()
	defer func() { stop(); sqltest.Require(t, <-finished) }()
	for deadline := time.Now().Add(8 * time.Second); ; {
		runs, err := s.TaskRuns(ctx, primary.ID, task.ID, "", 5)
		sqltest.Require(t, err)
		if len(runs) == 1 && runs[0].State == "succeeded" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("follow-up did not settle: %+v", runs)
		}
		time.Sleep(25 * time.Millisecond)
	}
	sqltest.Require(t, s.Tick(ctx, task.Due.Add(time.Minute)))
	sqltest.Require(t, s.Tick(ctx, task.Due.Add(time.Minute)))
	for _, session := range []chatdata.Session{primary, side, room} {
		messages, err := s.Messages(ctx, session.ID, 20)
		sqltest.Require(t, err)
		matches := 0
		for _, message := range messages {
			if message.Text == "读书计划已完成四项。" {
				matches++
			}
		}
		if (session.ID == primary.ID && matches != 1) || (session.ID != primary.ID && matches != 0) {
			t.Fatalf("wrong delivery target %s: %d", session.ID, matches)
		}
	}
}

func TestDynamicAppFollowupToolLimitsRepeatingSchedule(t *testing.T) {
	s, ctx := sqltest.Database(t)
	chat, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "有限应用跟进"})
	sqltest.Require(t, err)
	room, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp, Title: "读书进度"})
	sqltest.Require(t, err)
	publication, err := sqltest.SeedDynamicPage(ctx, s, room.ID, dynamicdata.Source{
		Title: "读书进度", HTML: "<!doctype html><html><head></head><body></body></html>",
		Program: `return {queries:{progress:({state})=>state}};`, InitialState: json.RawMessage(`{"completed":4}`),
	})
	sqltest.Require(t, err)
	queued, err := s.Submit(ctx, workdata.Submission{SessionID: chat.ID, Kind: "chat", Text: "安排有明确次数的应用跟进"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, queued.ID))
	creator, err := s.Claim(ctx, "limited-app-followup-creator", time.Minute)
	sqltest.Require(t, err)
	if creator.ID != queued.ID {
		t.Fatalf("unexpected originating work: %s", creator.ID)
	}
	registry := toolspkg.New(s, nil, nil, nil, nil, nil)
	const calendar = `"expression":"0 * * * *","zone":"UTC"`
	prefix := fmt.Sprintf(`{"app_id":%q,"version":%q,"target":"current","query":"progress","body":"检查已保存的进度",`,
		room.ID, publication.Version)
	execute := func(id, schedule string) string {
		return sqltest.Invoke(registry, ctx, creator, rttool.Call{ToolCall: llm.ToolCall{Arguments: prefix + schedule + "}", ID: id, Name: appstools.ScheduleDynamicAppFollowup}})
	}
	for _, schedule := range []string{
		calendar + `,"max_runs":0`,
		calendar + `,"max_runs":-1`,
		fmt.Sprintf(`"at":%q,"max_runs":1`, time.Now().Add(time.Hour).Format(time.RFC3339)),
	} {
		if result := execute("invalid-limit", schedule); !strings.Contains(result, `"error":"max_runs 只接受周期跟进的正整数次数`) || !strings.Contains(result, "Required fields:") {
			t.Fatalf("invalid schedule was not rejected at the tool: %s, result %s", schedule, result)
		}
	}
	valid := calendar + `,"max_runs":1`
	result := execute("finite-schedule", valid)
	var task schedulesdata.Task
	sqltest.Require(t, json.Unmarshal([]byte(result), &task))
	if task.ID == "" || task.SessionID != chat.ID || task.Cron != "0 * * * *" || task.MaxRuns != 1 || task.ScheduledRuns != 0 {
		t.Fatalf("expected a bounded app follow-up: %s", result)
	}
	if replay := execute("finite-schedule", valid); replay != result {
		t.Fatalf("replay changed the scheduled task: %s", replay)
	}
	for _, conflicting := range []string{calendar + `,"max_runs":2`, calendar} {
		if result := execute("finite-schedule", conflicting); result != rttool.ErrorResult("record changed or already exists") {
			t.Fatalf("same call changed the run limit: %s", result)
		}
	}
	sqltest.Require(t, s.Finish(ctx, creator, "已安排。", ""))
	sqltest.Require(t, s.Tick(ctx, task.Due))
	runs, err := s.TaskRuns(ctx, chat.ID, task.ID, "", 5)
	sqltest.Require(t, err)
	if len(runs) != 1 || runs[0].WorkID == "" || runs[0].Trigger != "scheduled" {
		t.Fatalf("automatic run was not admitted: %+v", runs)
	}
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, runs[0].WorkID))
	work, err := s.Claim(ctx, "limited-app-followup-worker", time.Minute)
	sqltest.Require(t, err)
	if work.ID != runs[0].WorkID {
		t.Fatalf("unexpected scheduled work: %s", work.ID)
	}
	evidence, err := s.ScheduledDynamicAppEvidence(ctx, work)
	sqltest.Require(t, err)
	if evidence == nil || evidence.AppID != room.ID || evidence.Version != publication.Version || evidence.Query != "progress" {
		t.Fatalf("finite run lost its authorised app query: %+v", evidence)
	}
	sqltest.Require(t, s.FinishResearch(ctx, work, "", "没有新进展"))
	sqltest.Require(t, s.Tick(ctx, task.Due.Add(time.Hour)))
	final, err := s.Task(ctx, chat.ID, task.ID)
	sqltest.Require(t, err)
	runs, err = s.TaskRuns(ctx, chat.ID, task.ID, "", 5)
	sqltest.Require(t, err)
	if final.MaxRuns != 1 || final.ScheduledRuns != 1 || final.State == "scheduled" || len(runs) != 1 || runs[0].DeliveryState != "quiet" {
		t.Fatalf("task did not stop after its approved occurrence: %+v, runs: %+v", final, runs)
	}
}
