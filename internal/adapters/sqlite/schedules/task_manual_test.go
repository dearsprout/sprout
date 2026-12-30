package schedules_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestManualTaskHTTP(t *testing.T) {
	for _, mode := range []string{schedulesdata.TaskReminder, schedulesdata.TaskFollowup} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			api := server.New(s, server.Config{})
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
			sqltest.Require(t, err)
			task, err := s.CreateTask(ctx, schedulesdata.Task{Mode: mode, SessionID: session.ID,
				Text: "检查新消息", Due: time.Now().UTC().Add(time.Hour), Interval: 3600})
			sqltest.Require(t, err)
			_, err = s.SetTaskPaused(ctx, session.ID, task.ID, true)
			sqltest.Require(t, err)
			snapshot, err := s.TaskDirectorySnapshot(ctx)
			sqltest.Require(t, err)
			after := snapshot.Revision
			check := func(state string) {
				t.Helper()
				events, through, err := s.TaskDirectoryEvents(ctx, after)
				sqltest.Require(t, err)
				if len(events) != 1 || events[0].Seq <= after || events[0].TaskID != task.ID || events[0].SessionID != session.ID {
					t.Fatalf("%s 的目录事件不符 %+v", state, events)
				}
				after = through
				got, err := s.Task(ctx, session.ID, task.ID)
				sqltest.Require(t, err)
				if got.RunState != state || got.State != "paused" || !got.Due.Equal(task.Due) {
					t.Fatalf("预期暂停且运行状态为 %s，实际 %+v", state, got)
				}
			}
			path := "/api/v1/tasks/" + task.ID + "/run?sessionId=" + session.ID
			body := fmt.Sprintf(`{"key":"%s"}`, strings.Repeat("测", 42)+"ab")
			post := func() {
				t.Helper()
				got := sqltest.SettingsRequest(t, api, http.MethodPost, path, body, http.StatusAccepted)
				if strings.TrimSpace(got) != `{"queued":true}` {
					t.Fatalf("运行响应不符 %s", got)
				}
			}
			post()
			post()
			runs, err := s.TaskRuns(ctx, session.ID, task.ID, "", 10)
			sqltest.Require(t, err)
			if len(runs) != 1 || runs[0].Trigger != "manual" {
				t.Fatalf("重复提交后的运行记录不符 %+v", runs)
			}
			if mode == schedulesdata.TaskFollowup {
				check("queued")
				work, err := s.Claim(ctx, "manual-task", time.Minute)
				sqltest.Require(t, err)
				if work.ID != runs[0].WorkID {
					t.Fatalf("跟进任务不符 %s", work.ID)
				}
				check("running")
				post()
				sqltest.Require(t, s.FinishResearch(ctx, work, "有新消息", "完成"))
			} else if runs[0].State != "succeeded" || runs[0].StartedAt == nil || runs[0].FinishedAt == nil {
				t.Fatalf("提醒未在入队事务中完成 %+v", runs[0])
			}
			check("pending_delivery")
			sqltest.Require(t, s.Tick(ctx, task.Due.Add(time.Second)))
			check("delivered")
			post()
			events, _, err := s.TaskDirectoryEvents(ctx, after)
			sqltest.Require(t, err)
			runs, err = s.TaskRuns(ctx, session.ID, task.ID, "", 10)
			sqltest.Require(t, err)
			if len(events) != 0 || len(runs) != 1 || runs[0].DeliveryState != "delivered" {
				t.Fatalf("完成后重试产生额外事件或运行 %+v %+v", events, runs)
			}
			task.Mode = schedulesdata.TaskReminder
			if mode == schedulesdata.TaskReminder {
				task.Mode = schedulesdata.TaskFollowup
			}
			_, err = s.UpdateTask(ctx, task)
			sqltest.Require(t, err)
			post()
			runs, err = s.TaskRuns(ctx, session.ID, task.ID, "", 10)
			sqltest.Require(t, err)
			if len(runs) != 1 {
				t.Fatalf("切换任务类型后重复执行 %+v", runs)
			}
		})
	}
}

func TestManualTaskHTTPKeyScopeAndErrors(t *testing.T) {
	s, ctx := sqltest.Database(t)
	api := server.New(s, server.Config{})
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	post := func(id, owner, body string, code int) {
		t.Helper()
		sqltest.SettingsRequest(t, api, http.MethodPost, "/api/v1/tasks/"+id+"/run?sessionId="+owner, body, code)
	}
	post("missing", session.ID, "", 404)
	for _, id := range []string{"first", "second"} {
		_, err := s.CreateTask(ctx, schedulesdata.Task{ID: id, SessionID: session.ID, Text: "阅读", Due: time.Now().UTC().Add(time.Hour)})
		sqltest.Require(t, err)
		post(id, "", "", 400)
		post(id, "another", "", 404)
		post(id, session.ID, `{"key":1}`, 400)
		post(id, session.ID, `{"key":"`+strings.Repeat("测", 43)+`"}`, 400)
		post(id, session.ID, `{"key":"shared"}`, 202)
		post(id, session.ID, `{"key":"shared"}`, 202)
		post(id, session.ID, "", 202)
		post(id, session.ID, "{}", 202)
		var history struct{ Runs []schedulesdata.TaskRun }
		raw := sqltest.PCRequest(t, api, http.MethodGet, "/api/v1/tasks/"+id+"/runs?sessionId="+session.ID, "", 200)
		sqltest.Require(t, json.Unmarshal(raw, &history))
		if len(history.Runs) != 3 {
			t.Fatalf("任务 %s 的独立请求数不符 %+v", id, history.Runs)
		}
		if id == "first" {
			sqltest.Require(t, s.CancelTask(ctx, session.ID, id))
		} else {
			sqltest.Require(t, s.ArchiveTask(ctx, session.ID, id))
		}
		post(id, session.ID, `{"key":"shared"}`, 409)
		post(id, session.ID, "", 409)
	}
}
