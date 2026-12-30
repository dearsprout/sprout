package schedules_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestScheduledTaskDirectory(t *testing.T) {
	s, ctx := sqltest.Database(t)
	handler := server.New(s, server.Config{})
	const directory = "/api/v1/tasks/directory"
	const eventsPath = "/api/v1/tasks/events"
	request := func(method, path string, status int, result any) {
		t.Helper()
		response := sqltest.ReadingRequest(ctx, handler, method, path, "")
		if response.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, response.Code, status, response.Body)
		}
		if result != nil {
			sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), result))
		}
	}
	snapshot := func() schedulesdata.TaskDirectorySnapshot {
		t.Helper()
		var result schedulesdata.TaskDirectorySnapshot
		request(http.MethodGet, directory, 200, &result)
		return result
	}
	taskPath := func(id, session string) string {
		return "/api/v1/tasks/" + url.PathEscape(id) + "?sessionId=" + url.QueryEscape(session)
	}
	var caps struct{ ScheduledTaskDirectory bool }
	request(http.MethodGet, "/api/v1/sessions/capabilities", 200, &caps)
	if !caps.ScheduledTaskDirectory || snapshot().Tasks == nil {
		t.Fatal("directory capability or empty list is missing")
	}
	request(http.MethodGet, eventsPath+"?afterSeq=-1", 400, nil)
	for _, path := range []string{directory, eventsPath} {
		cross := httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path, nil)
		cross.Header.Set("Origin", "https://elsewhere.example")
		denied := httptest.NewRecorder()
		handler.ServeHTTP(denied, cross)
		if denied.Code != 403 {
			t.Fatalf("%s bypassed same-origin access: %d", path, denied.Code)
		}
	}
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	side, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "旁聊"})
	sqltest.Require(t, err)
	move, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "待归档旁聊"})
	sqltest.Require(t, err)
	now := time.Now().UTC()
	create := func(id, owner, text string, due time.Time) schedulesdata.Task {
		t.Helper()
		task, err := s.CreateTask(ctx, schedulesdata.Task{ID: id, SessionID: owner, Text: text, Due: due})
		sqltest.Require(t, err)
		return task
	}
	mainTask := create("", primary.ID, "同名任务", now.Add(time.Hour))
	pausedTask := create("", side.ID, "旁聊暂停项", now.Add(time.Hour))
	pausedTask, err = s.SetTaskPaused(ctx, side.ID, pausedTask.ID, true)
	sqltest.Require(t, err)
	movable := create("", move.ID, mainTask.Text, now.Add(time.Hour))
	archivedTask := create("", side.ID, "已归档任务", now.Add(time.Hour))
	sqltest.Require(t, s.ArchiveTask(ctx, side.ID, archivedTask.ID))
	done := create("", side.ID, "已完成单次", now)
	sqltest.Require(t, s.Tick(ctx, now.Add(time.Second)))
	cancelled := create("", side.ID, "已取消任务", now.Add(time.Hour))
	sqltest.Require(t, s.CancelTask(ctx, side.ID, cancelled.ID))
	systemID := recorderr.NewID()
	_, err = s.Pool.ExecContext(ctx, `INSERT INTO jobs(job_id,schedule_kind,schedule_expression)
		VALUES(?1,'once','')`, systemID)
	sqltest.Require(t, err)

	first := snapshot()
	if first.Revision <= 0 {
		t.Fatal("task mutations did not advance the directory cursor")
	}
	assertTasks := func(rows []schedulesdata.Task, expected map[string]string) {
		t.Helper()
		for _, row := range rows {
			switch row.ID {
			case archivedTask.ID, done.ID, cancelled.ID, systemID:
				t.Fatalf("closed or system definition leaked into the directory: %+v", row)
			case mainTask.ID, pausedTask.ID, movable.ID:
				if row.SessionID != expected[row.ID] || (row.State == "paused") != (row.ID == pausedTask.ID) {
					t.Fatalf("directory row has the wrong owner or status: %+v", row)
				}
				delete(expected, row.ID)
			}
		}
		if len(expected) != 0 {
			t.Fatalf("missing definitions: %+v", expected)
		}
	}
	assertTasks(first.Tasks, map[string]string{mainTask.ID: primary.ID, pausedTask.ID: side.ID, movable.ID: move.ID})
	var details schedulesdata.Task
	request(http.MethodGet, taskPath(archivedTask.ID, side.ID), 200, &details)
	if details.ArchivedAt == nil {
		t.Fatal("archived historical definition is unavailable")
	}
	details = schedulesdata.Task{}
	request(http.MethodGet, taskPath(done.ID, side.ID), 200, &details)
	if details.State != "delivered" {
		t.Fatalf("single-run fixture did not complete: %+v", details)
	}

	api := httptest.NewServer(handler)
	t.Cleanup(api.Close)
	openStream := func(after, last int64) func() schedulesdata.TaskDirectoryEvent {
		t.Helper()
		streamCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		t.Cleanup(cancel)
		req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, fmt.Sprintf("%s%s?afterSeq=%d", api.URL, eventsPath, after), nil)
		sqltest.Require(t, err)
		if last > 0 {
			req.Header.Set("Last-Event-ID", fmt.Sprint(last))
		}
		response, err := api.Client().Do(req)
		sqltest.Require(t, err)
		t.Cleanup(func() { _ = response.Body.Close() })
		if response.StatusCode != 200 || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
			t.Fatalf("task directory SSE: %d %s", response.StatusCode, response.Header.Get("Content-Type"))
		}
		scanner := bufio.NewScanner(response.Body)
		if !scanner.Scan() || scanner.Text() != ": connected" {
			t.Fatalf("task directory SSE did not connect: %v", scanner.Err())
		}
		return func() schedulesdata.TaskDirectoryEvent {
			t.Helper()
			defer cancel()
			var name, id string
			for scanner.Scan() {
				line := scanner.Text()
				if value, ok := strings.CutPrefix(line, "event: "); ok {
					name = value
				}
				if value, ok := strings.CutPrefix(line, "id: "); ok {
					id = value
				}
				if value, ok := strings.CutPrefix(line, "data: "); ok {
					var event schedulesdata.TaskDirectoryEvent
					sqltest.Require(t, json.Unmarshal([]byte(value), &event))
					if name != "task.updated" || id != fmt.Sprint(event.Seq) {
						t.Fatalf("invalid task directory SSE: %s %s %s", name, id, value)
					}
					return event
				}
			}
			t.Fatalf("task directory SSE event not received: %v", scanner.Err())
			return schedulesdata.TaskDirectoryEvent{}
		}
	}
	read := openStream(first.Revision, 0)
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		return transaction.AppendEvent(ctx, tx, primary.ID, "", "work.completed", "", "", nil)
	}))
	empty, skipped, err := s.TaskDirectoryEvents(ctx, first.Revision)
	sqltest.Require(t, err)
	if len(empty) != 0 || skipped <= first.Revision {
		t.Fatalf("non-task event was not scanned silently: %v, %d", empty, skipped)
	}
	movable.Text = "同一 ID 的最新标题"
	movable, err = s.UpdateTask(ctx, movable)
	sqltest.Require(t, err)
	edited := read()
	if edited.Seq <= skipped || edited.SessionID != move.ID || edited.TaskID != movable.ID {
		t.Fatalf("edit SSE has wrong owner or sequence: %+v", edited)
	}

	archive := true
	_, err = s.ChangeSession(ctx, move.ID, chatdata.SessionChange{Archived: &archive})
	sqltest.Require(t, err)
	routed := openStream(0, edited.Seq)()
	if routed.Seq <= edited.Seq || routed.SessionID != primary.ID || routed.TaskID != movable.ID {
		t.Fatalf("replay of the re-routed definition: %+v", routed)
	}
	after := snapshot()
	if after.Revision < routed.Seq {
		t.Fatalf("re-routed directory: %+v", after)
	}
	assertTasks(after.Tasks, map[string]string{mainTask.ID: primary.ID, pausedTask.ID: side.ID, movable.ID: primary.ID})
	request(http.MethodGet, taskPath(movable.ID, move.ID), 404, nil)
	request(http.MethodGet, taskPath(movable.ID, primary.ID), 200, &details)
	for _, row := range after.Tasks {
		if row.ID == movable.ID && (row.Text != movable.Text || row.Text != details.Text) {
			t.Fatalf("re-routed task lost its latest edit: %+v", row)
		}
	}
	remaining, scannedThrough, err := s.TaskDirectoryEvents(ctx, routed.Seq)
	sqltest.Require(t, err)
	if len(remaining) != 0 || scannedThrough != after.Revision {
		t.Fatalf("mirrored source move leaked into owner updates: %v, %d", remaining, scannedThrough)
	}
	request(http.MethodPost, "/api/v1/tasks/"+pausedTask.ID+"/run?sessionId="+side.ID, http.StatusAccepted, nil)
	manual := openStream(after.Revision, 0)()
	if manual.Seq <= after.Revision || manual.TaskID != pausedTask.ID || manual.SessionID != side.ID {
		t.Fatalf("手动运行的目录事件不符 %+v", manual)
	}
	for _, id := range []string{"directory", "events"} {
		created := create(id, primary.ID, "既有自定义任务 ID", now.Add(time.Hour))
		var detail schedulesdata.Task
		request(http.MethodGet, taskPath(id, primary.ID), 200, &detail)
		if detail.ID != created.ID || detail.SessionID != primary.ID {
			t.Fatalf("legacy named task was masked: %+v", detail)
		}
	}
}
