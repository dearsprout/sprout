package activity_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestActivityMonitorPublishesAndClearsLiveStatusSSE(t *testing.T) {
	s, dbctx := sqltest.Database(t)
	ctx, cancel := context.WithTimeout(dbctx, 10*time.Second)
	defer cancel()
	const privateText = "private text exists only in the real conversation"
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "live status monitor"})
	sqltest.Require(t, err)
	work, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, GoalCategory: "interests", Text: privateText})
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE work_items SET priority=1000 WHERE work_id=?1`, work.ID)
	sqltest.Require(t, err)
	lease, err := s.Claim(ctx, "monitored-work-lease", time.Minute)
	sqltest.Require(t, err)
	if lease.ID != work.ID {
		t.Fatalf("claimed %q, want %q", lease.ID, work.ID)
	}

	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		// The activity-feed observer shares the worker but has a separate,
		// explicitly evidence-bearing contract. The old live-title inference
		// below must still receive only the phase description, never source text.
		var request struct {
			Messages []struct{ Role, Content string }
			Tools    []json.RawMessage
		}
		if err == nil && json.Unmarshal(body, &request) == nil && len(request.Messages) > 0 && strings.HasPrefix(request.Messages[0].Content, strings.TrimSpace(promptdata.Resolve(ctx, "activity/rules"))) {
			if len(request.Tools) != 0 {
				t.Error("activity observer received execution tools")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"title\":\"目标\",\"subtitle\":\"兴趣\",\"status_title\":\"设置目标\"}"}}]}`)
			return
		}
		if err != nil || strings.Contains(string(body), privateText) || strings.Contains(string(body), work.ID) ||
			!strings.Contains(string(body), `"model":"test-monitor"`) || !strings.Contains(string(body), "设置目标") {
			t.Errorf("monitor sent unexpected data: %s (%v)", body, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"unused prose","tool_calls":[{"id":"status","type":"function","function":{"name":"activity_monitor.set_activity_thread_subtitle","arguments":"{\"title\":\"梳理兴趣方向\"}"}}]}}]}`)
	}))
	defer model.Close()
	app := httptest.NewServer(server.New(s, server.Config{}))
	defer app.Close()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, app.URL+"/api/v1/sessions/"+session.ID+"/assistant-status/events", nil)
	sqltest.Require(t, err)
	stream, err := app.Client().Do(request)
	sqltest.Require(t, err)
	defer stream.Body.Close()
	if stream.StatusCode != http.StatusOK {
		t.Fatalf("status stream returned %d", stream.StatusCode)
	}
	reader := bufio.NewScanner(stream.Body)
	read := func() activitydata.AssistantStatus {
		t.Helper()
		for reader.Scan() {
			if payload, ok := strings.CutPrefix(reader.Text(), "data: "); ok {
				var status activitydata.AssistantStatus
				sqltest.Require(t, json.Unmarshal([]byte(payload), &status))
				return status
			}
		}
		t.Fatalf("status stream ended before the expected frame: %v", reader.Err())
		return activitydata.AssistantStatus{}
	}
	initial := read()
	if initial.Status != activitydata.AssistantWorking || initial.ActivityDescription != "设置目标" || initial.MessageID == "" {
		t.Fatalf("initial status frame: %+v", initial)
	}
	runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: model.URL, Model: "main", Models: []string{"test-monitor"}}, nil, nil, nil, nil)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		runtime.RunActivityMonitor(ctx, func(context.Context, string) (string, error) { return "test-monitor", nil })
	}()
	defer func() { cancel(); <-stopped }()

	updated := read()
	if updated.ActivityDescription != "梳理兴趣方向" || updated.WorkID != work.ID || updated.Status != initial.Status ||
		updated.Revision == initial.Revision || updated.MessageID != initial.MessageID {
		t.Fatalf("generated activity frame: %+v", updated)
	}
	sqltest.Require(t, s.CancelWork(ctx, work.ID))
	ended := read()
	if ended.Status != activitydata.AssistantOnline || ended.ActivityDescription != "" || ended.WorkID != "" || ended.Revision == updated.Revision {
		t.Fatalf("finished activity frame: %+v", ended)
	}
	messages, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(messages) != 1 || messages[0].Text != privateText || calls.Load() != 1 {
		t.Fatalf("monitor modified the conversation or reran its phase: messages=%+v calls=%d", messages, calls.Load())
	}
}
