package goals_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestGoalBodyWriteLimits(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	body := strings.Repeat("x", goalsdata.MaxBodyBytes)
	tooLong := body + "x"
	invalid := func(err error) {
		t.Helper()
		if !errors.Is(err, recorderr.ErrInvalid) {
			t.Fatalf("expected oversized body to be rejected, got %v", err)
		}
	}
	_, err = s.CreateGoal(ctx, session.ID, goalsdata.Creation{Body: tooLong})
	invalid(err)
	_, err = s.CreateTrackingGoal(ctx, session.ID, goalsdata.Creation{Body: tooLong}, "follow-up")
	invalid(err)
	goal, err := s.CreateGoal(ctx, session.ID, goalsdata.Creation{Body: body})
	sqltest.Require(t, err)
	_, err = s.UpdateGoal(ctx, session.ID, goal.ID, goalsdata.Change{Revision: goal.Revision, Body: &tooLong})
	invalid(err)
	_, err = s.AppendGoalEntry(ctx, session.ID, goal.ID, recorderr.NewID(), tooLong)
	invalid(err)
}

func TestGoalRevisionAndTimeline(t *testing.T) {
	s, ctx := sqltest.Database(t)
	owner, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "goal owner"})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "other session"})
	sqltest.Require(t, err)
	goal, err := s.CreateGoal(ctx, owner.ID, goalsdata.Creation{ID: "current", Body: "Current goal"})
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE goal_entries SET entry_id='old-entry',created_at=?2 WHERE session_id=?1 AND goal_id=?3`, owner.ID, common.TimeBind(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)), goal.ID)
	sqltest.Require(t, err)
	if goal.Status != goalsdata.Active || goal.CreatedAt == nil {
		t.Fatalf("fresh goal = %+v", goal)
	}

	if _, err := s.Goal(ctx, other.ID, goal.ID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("cross-session lookup = %v", err)
	}
	body, status := "Updated goal", goalsdata.Completed
	results := make(chan error, 2)
	go func() {
		_, e := s.UpdateGoal(ctx, owner.ID, goal.ID, goalsdata.Change{Revision: goal.Revision, Body: &body})
		results <- e
	}()
	go func() {
		_, e := s.UpdateGoal(ctx, owner.ID, goal.ID, goalsdata.Change{Revision: goal.Revision, Status: &status})
		results <- e
	}()
	first, second := <-results, <-results
	if !((first == nil && errors.Is(second, recorderr.ErrConflict)) || (second == nil && errors.Is(first, recorderr.ErrConflict))) {
		t.Fatalf("concurrent updates = %v and %v", first, second)
	}
	for i := range 35 {
		_, err := s.AppendGoalEntry(ctx, owner.ID, goal.ID, fmt.Sprintf("%02d", i), "Test progress")
		sqltest.Require(t, err)
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE goal_entries SET created_at='2026-01-01 00:00:00.000000000+00:00' WHERE session_id=?1 AND entry_id<>'old-entry'`, owner.ID)
	sqltest.Require(t, err)
	entries, err := s.GoalEntries(ctx, owner.ID, goal.ID, nil)
	sqltest.Require(t, err)
	if len(entries) != goalsdata.PageSize+1 || entries[0].ID != "34" {
		t.Fatalf("first page = %+v", entries)
	}
	last := entries[goalsdata.PageSize-1]
	tail, err := s.GoalEntries(ctx, owner.ID, goal.ID, &goalsdata.Cursor{At: last.At, ID: last.ID})
	sqltest.Require(t, err)
	if len(tail) != 6 || tail[len(tail)-1].ID != "old-entry" {
		t.Fatalf("second page = %+v", tail)
	}
	if _, err := s.AppendGoalEntry(ctx, other.ID, goal.ID, "foreign", "Test"); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("cross-session append = %v", err)
	}
}

func TestGoalCreationActivityHTTPAndTools(t *testing.T) {
	s, ctx := sqltest.Database(t)
	owner, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "goal owner"})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "other session"})
	sqltest.Require(t, err)
	api := server.New(s, server.Config{})
	request := func(method, path, body string, status int, response any) {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, status, rec.Body)
		}
		if response != nil {
			sqltest.Require(t, json.Unmarshal(rec.Body.Bytes(), response))
		}
	}
	base := "/api/v1/sessions/" + owner.ID + "/goals"
	const original = `{"id":"reading","body":"Read every day.","title":"Read daily","summary":"Start with ten pages.","category":"interests"}`
	var item goalsdata.Goal
	request(http.MethodPost, base, original, http.StatusCreated, &item)
	request(http.MethodPost, base, original, http.StatusCreated, nil)
	request(http.MethodPost, base, `{"id":"reading","body":"Read every day."}`, http.StatusCreated, nil)
	for _, body := range []string{
		`{"id":"reading","body":"another"}`,
		`{"id":"reading","body":"Read every day.","title":"another"}`,
		`{"id":"reading","body":"Read every day.","summary":"another"}`,
		`{"id":"reading","body":"Read every day.","category":"health"}`,
	} {
		request(http.MethodPost, base, body, http.StatusConflict, nil)
	}
	request(http.MethodPost, base, `{"body":"example","category":"other"}`, http.StatusBadRequest, nil)
	if item.Title != "Read daily" || item.Summary != "Start with ten pages." || item.Category != "interests" || item.CreatedAt == nil || item.Revision != 1 {
		t.Fatalf("new goal = %+v", item)
	}
	var page struct {
		Entries []struct {
			goalsdata.Entry
			CreatedAt time.Time
		}
	}
	request(http.MethodGet, base+"/reading/entries", "", http.StatusOK, &page)
	if len(page.Entries) != 1 || page.Entries[0].Kind != goalsdata.Created || page.Entries[0].Title != item.Title ||
		page.Entries[0].Body != item.Summary || !page.Entries[0].CreatedAt.Equal(*item.CreatedAt) {
		t.Fatalf("initial activity = %+v", page.Entries)
	}
	created := page.Entries[0]
	request(http.MethodPatch, base+"/reading", `{"revision":1,"title":"New title","summary":"New summary","category":"health"}`, http.StatusOK, &item)
	if item.Title != "New title" || item.Summary != "New summary" || item.Category != "health" || item.Revision != 2 {
		t.Fatalf("updated goal = %+v", item)
	}
	request(http.MethodPost, base, original, http.StatusConflict, nil)
	request(http.MethodGet, base+"/reading/entries", "", http.StatusOK, &page)
	if len(page.Entries) != 1 || page.Entries[0] != created {
		t.Fatalf("metadata edit changed the first activity: %+v", page.Entries)
	}
	var listed []goalsdata.Goal
	request(http.MethodGet, base, "", http.StatusOK, &listed)
	if len(listed) != 1 || listed[0].Title != item.Title || listed[0].Summary != item.Summary || listed[0].Category != item.Category {
		t.Fatalf("listed goal metadata = %+v", listed)
	}
	foreign := "/api/v1/sessions/" + other.ID + "/goals"
	request(http.MethodGet, foreign, "", http.StatusOK, &listed)
	if len(listed) != 0 {
		t.Fatalf("foreign goals = %+v", listed)
	}
	request(http.MethodGet, foreign+"/reading/entries", "", http.StatusNotFound, nil)

	registry := toolspkg.New(s, nil, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: recorderr.NewID(), SessionID: owner.ID, GoalCategory: "health"}}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"body":"Walk each morning.\nTry twenty minutes.","title":"Morning walks"}`, ID: "create", Name: "goal.create"}}
	for range 2 {
		var result goalsdata.Goal
		sqltest.Require(t, json.Unmarshal([]byte(sqltest.Invoke(registry, ctx, work, call)), &result))
		if result.Title != "Morning walks" || result.Summary != "Walk each morning. Try twenty minutes." || result.Category != "health" || result.CreatedAt == nil {
			t.Fatalf("model goal = %+v", result)
		}
		entries, err := s.GoalEntries(ctx, owner.ID, result.ID, nil)
		sqltest.Require(t, err)
		if len(entries) != 1 || entries[0].Kind != goalsdata.Created || entries[0].Body != result.Summary || !entries[0].At.Equal(*result.CreatedAt) {
			t.Fatalf("model activity = %+v", entries)
		}
	}
}

func TestGoalCreationActivityIsAtomicAndConcurrent(t *testing.T) {
	s, ctx := sqltest.Database(t)
	owner, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "goal owner"})
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `CREATE TRIGGER test_reject_initial_goal BEFORE INSERT ON goal_entries WHEN NEW.goal_id='rejected-initial-entry' AND NEW.kind='created' BEGIN SELECT RAISE(ABORT,'controlled initial goal failure'); END`)
	sqltest.Require(t, err)
	t.Cleanup(func() {
		_, err := s.Pool.ExecContext(context.WithoutCancel(ctx), `DROP TRIGGER IF EXISTS test_reject_initial_goal`)
		sqltest.Require(t, err)
	})
	input := goalsdata.Creation{ID: "rejected-initial-entry", Body: strings.Repeat("短进度", 300)}
	if _, err := s.CreateGoal(ctx, owner.ID, input); err == nil || errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("expected initial activity insert to fail, got %v", err)
	}
	if _, err := s.Goal(ctx, owner.ID, input.ID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("failed initial activity left its goal: %v", err)
	}
	rolledBack, err := s.Events(ctx, owner.ID, 0, 100)
	sqltest.Require(t, err)
	if len(rolledBack) != 0 {
		t.Fatalf("failed initial activity left an event: %+v", rolledBack)
	}
	_, err = s.Pool.ExecContext(ctx, `DROP TRIGGER test_reject_initial_goal`)
	sqltest.Require(t, err)
	const callers = 8
	start := make(chan struct{})
	results := make(chan error, callers)
	for range callers {
		go func() {
			<-start
			_, err := s.CreateGoal(ctx, owner.ID, input)
			results <- err
		}()
	}
	close(start)
	for range callers {
		sqltest.Require(t, <-results)
	}
	goal, err := s.Goal(ctx, owner.ID, input.ID)
	sqltest.Require(t, err)
	entries, err := s.GoalEntries(ctx, owner.ID, goal.ID, nil)
	sqltest.Require(t, err)
	if goal.Body != input.Body || goal.Revision != 1 || len(entries) != 1 || entries[0].Kind != goalsdata.Created ||
		len(entries[0].Title) > goalsdata.MaxTitleBytes || len(entries[0].Body) > goalsdata.MaxSummaryBytes ||
		!utf8.ValidString(entries[0].Title) || !utf8.ValidString(entries[0].Body) {
		t.Fatalf("concurrent create or preview = revision %d, entries %+v", goal.Revision, entries)
	}
}

func TestGoalUpdatesReplayOnceAfterCommit(t *testing.T) {
	s, ctx := sqltest.Database(t)
	owner, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Goals event owner"})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Other goals event scope"})
	sqltest.Require(t, err)
	input := goalsdata.Creation{ID: "read-a-novel", Body: "Read a novel"}
	goal, err := s.CreateGoal(ctx, owner.ID, input)
	sqltest.Require(t, err)
	_, err = s.CreateGoal(ctx, owner.ID, input)
	sqltest.Require(t, err)
	initial, err := s.Events(ctx, owner.ID, 0, 100)
	sqltest.Require(t, err)
	if len(initial) != 1 || initial[0].Type != "goal.updated" || !strings.Contains(string(initial[0].Data), `"change":"created"`) {
		t.Fatalf("create or idempotent create projection: %+v", initial)
	}
	const added = "Read the first chapter"
	const entryID = "chapter-one"
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := s.AppendGoalEntry(ctx, owner.ID, goal.ID, entryID, added)
			results <- err
		}()
	}
	for range 2 {
		sqltest.Require(t, <-results)
	}
	if _, err := s.AppendGoalEntry(ctx, owner.ID, goal.ID, entryID, "Different text"); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("conflicting progress retry: %v", err)
	}
	if _, err := s.AppendGoalEntry(ctx, other.ID, goal.ID, entryID, added); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("other conversation could append progress: %v", err)
	}
	name := "Finish the novel"
	change := goalsdata.Change{Revision: goal.Revision, Metadata: goalsdata.Metadata{Title: &name}}
	updated, err := s.UpdateGoal(ctx, owner.ID, goal.ID, change)
	sqltest.Require(t, err)
	if updated.Revision != goal.Revision+1 {
		t.Fatalf("progress changed the parent revision: %+v", updated)
	}
	if _, err := s.UpdateGoal(ctx, owner.ID, goal.ID, change); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("stale edit did not conflict: %v", err)
	}
	entries, err := s.GoalEntries(ctx, owner.ID, goal.ID, nil)
	sqltest.Require(t, err)
	list, err := s.Goals(ctx, owner.ID)
	sqltest.Require(t, err)
	if len(list) != 1 || list[0].Title != name || len(entries) != 2 || entries[0].ID != entryID || entries[0].Body != added || entries[0].Kind != goalsdata.Progress || entries[1].Kind != goalsdata.Created {
		t.Fatalf("re-read did not see the committed goal and one entry: list=%+v entries=%+v", list, entries)
	}
	foreign, err := s.Events(ctx, other.ID, 0, 100)
	sqltest.Require(t, err)
	if len(foreign) != 0 {
		t.Fatalf("goal changes escaped their conversation: %+v", foreign)
	}
	stream := httptest.NewServer(server.New(s, server.Config{}))
	defer stream.Close()
	streamCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	request, err := http.NewRequestWithContext(streamCtx, http.MethodGet, stream.URL+"/api/v1/sessions/"+owner.ID+"/events", nil)
	sqltest.Require(t, err)
	request.Header.Set("Last-Event-ID", fmt.Sprint(initial[0].Seq))
	response, err := stream.Client().Do(request)
	sqltest.Require(t, err)
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("goal replay stream responded with %d", response.StatusCode)
	}
	want := []struct{ change, entryID string }{{"progress_added", entryID}, {"updated", ""}}
	scanner := bufio.NewScanner(response.Body)
	after := initial[0].Seq
	for scanner.Scan() {
		line, found := strings.CutPrefix(scanner.Text(), "data: ")
		if !found {
			continue
		}
		var event chatdata.Event
		sqltest.Require(t, json.Unmarshal([]byte(line), &event))
		var eventData struct{ GoalID, Change, EntryID string }
		sqltest.Require(t, json.Unmarshal(event.Data, &eventData))
		if event.Type != "goal.updated" || event.Seq <= after || eventData.GoalID != goal.ID ||
			eventData.Change != want[0].change || eventData.EntryID != want[0].entryID {
			t.Fatalf("unexpected replay frame: %+v", event)
		}
		after = event.Seq
		want = want[1:]
		if len(want) == 0 {
			break
		}
	}
	sqltest.Require(t, scanner.Err())
	if len(want) != 0 {
		t.Fatalf("stream missed updates: %+v", want)
	}
	extra, err := s.Events(ctx, owner.ID, after, 100)
	sqltest.Require(t, err)
	if len(extra) != 0 {
		t.Fatalf("retry, rejected edit, or read produced extra events: %+v", extra)
	}
}

func TestModelReusedToolIDKeepsBothGoalProgressEntries(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Audit repeated tool identity"})
	sqltest.Require(t, err)
	goal, err := s.CreateGoal(ctx, session.ID, goalsdata.Creation{ID: "reading", Body: "Read the book"})
	sqltest.Require(t, err)
	const callID = "provider-progress-id"
	progress := []string{"Read the first chapter", "Read the second chapter"}
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		turn := int(requests.Add(1)) - 1
		if turn == 0 {
			fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"load","type":"function","function":{"name":"tool__load","arguments":"{\"paths\":[\"goal\"]}"}}]}}]}`)
			return
		}
		if turn > 1 {
			var input struct {
				Messages []struct {
					Role   string
					CallID string `json:"tool_call_id"`
				}
			}
			if err := sqltest.DecodeModelFixture(r.Body, &input); err != nil || len(input.Messages) == 0 {
				t.Errorf("invalid model request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			last := input.Messages[len(input.Messages)-1]
			if last.Role != "tool" || last.CallID != callID {
				t.Errorf("provider call identity changed on the wire: %+v", last)
			}
		}
		if turn <= len(progress) {
			args, _ := json.Marshal(map[string]string{"id": goal.ID, "body": progress[turn-1]})
			fmt.Fprintf(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":%q,"type":"function","function":{"name":"goal.create_entry","arguments":%q}}]}}]}`, callID, args)
			return
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Progress saved."}}]}`)
	}))
	defer model.Close()
	work, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "Save progress for both chapters"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, work.ID))
	runCtx, stop := context.WithTimeout(ctx, 8*time.Second)
	done := make(chan error, 1)
	runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: model.URL, Model: "fixture"}, nil, nil, nil, nil)
	go func() { done <- runtime.Run(runCtx) }()
	defer func() { stop(); sqltest.Require(t, <-done) }()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for work.State != "completed" && work.State != "failed" {
		select {
		case <-runCtx.Done():
			t.Fatal(runCtx.Err())
		case <-ticker.C:
			work, err = s.WorkByID(ctx, session.ID, work.ID)
			sqltest.Require(t, err)
		}
	}
	entries, err := s.GoalEntries(ctx, session.ID, goal.ID, nil)
	sqltest.Require(t, err)
	if work.State != "completed" || requests.Load() != 4 || len(entries) != 3 ||
		entries[0].Body != progress[1] || entries[1].Body != progress[0] || entries[0].ID == entries[1].ID {
		t.Fatalf("model rounds collided: state=%s requests=%d entries=%+v", work.State, requests.Load(), entries)
	}
	var traces int
	err = s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM tool_calls c JOIN chat_events e USING(event_seq)
		JOIN tool_outputs o USING(tool_execution_id) WHERE e.request_id=?1 AND c.tool_name='goal.create_entry' AND c.status='completed' AND o.status='completed'`, work.ID).Scan(&traces)
	sqltest.Require(t, err)
	if traces != 2 {
		t.Fatalf("expected one successful receipt per model round, got %d", traces)
	}
	events, err := s.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	var changes int
	for _, event := range events {
		if event.Type == "goal.updated" && strings.Contains(string(event.Data), `"change":"progress_added"`) {
			changes++
		}
	}
	if changes != 2 {
		t.Fatalf("expected two distinct goal updates, got %d", changes)
	}
}
