package chat_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/watchers"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type checkHost struct {
	stdout string
	seen   string
	calls  int
	block  chan struct{}
}

func (h *checkHost) ReadScript(string) (string, error) { return "saved", nil }
func (h *checkHost) RunScript(ctx context.Context, w data.Watcher, state []byte) (data.ScriptOutput, error) {
	h.calls++
	h.seen = string(state)
	if h.block != nil {
		close(h.block)
		<-ctx.Done()
		return data.ScriptOutput{}, ctx.Err()
	}
	code := 0
	return data.ScriptOutput{Stdout: []byte(h.stdout), State: []byte(fmt.Sprint(h.calls)), ExitCode: &code}, nil
}
func scriptFixture(t *testing.T) (*sqlite.Store, context.Context, *watchers.Service, *checkHost, data.Watcher) {
	t.Helper()
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	h := &checkHost{stdout: `{"status":"wake","summary":"changed","data":{"text":"external"}}`}
	svc := &watchers.Service{Host: h, Store: s}
	s.SetWatcherStop(svc.Stop)
	w := data.Watcher{SessionID: session.ID, ID: "check", Name: "test", Prompt: "notify on changes", Trigger: "script", ScriptPath: "check.sh", Script: "saved", Interval: 60, Timeout: 10, Enabled: true, SHA: fmt.Sprintf("%x", sha256.Sum256([]byte("saved")))}
	w.Authorization = w.Binding()
	return s, ctx, svc, h, w
}

func TestWatcherCommitAndReplay(t *testing.T) {
	s, ctx, svc, h, w := scriptFixture(t)
	read := func() data.Watcher {
		t.Helper()
		v, err := s.Watcher(ctx, w.SessionID, w.ID)
		sqltest.Require(t, err)
		return v
	}
	assert := func(n int, state string) {
		t.Helper()
		var got int
		var value []byte
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM work_items WHERE kind='research'),content FROM watchers`).Scan(&got, &value))
		if got != n || string(value) != state {
			t.Fatalf("work=%d state=%s", got, value)
		}
	}
	first, err := svc.Run(ctx, w, "baseline", 1)
	sqltest.Require(t, err)
	if first.Observation.Status != "wake" {
		t.Fatal(first)
	}
	assert(0, "1")
	w = read()
	_, err = svc.Run(ctx, w, "dry_run", 0)
	sqltest.Require(t, err)
	if h.seen != "1" {
		t.Fatal(h.seen)
	}
	assert(0, "1")
	h.stdout = `{"status":"silent"}`
	_, err = svc.Run(ctx, w, "manual", 0)
	sqltest.Require(t, err)
	assert(0, "3")
	w = read()
	h.stdout = `{"status":"wake","summary":"changed","data":{"text":"external ghp_0123456789abcdef"}}`
	_, err = s.Pool.ExecContext(ctx, `CREATE TRIGGER crash BEFORE UPDATE OF content ON watchers
 WHEN EXISTS(SELECT 1 FROM work_items WHERE kind='research') BEGIN SELECT RAISE(ABORT,'crash'); END`)
	sqltest.Require(t, err)
	r, err := svc.Run(ctx, w, "manual", 0)
	if err == nil || !strings.Contains(err.Error(), "crash") {
		t.Fatal(err)
	}
	assert(0, "3")
	_, err = s.Pool.ExecContext(ctx, "DROP TRIGGER crash")
	sqltest.Require(t, err)
	// Reopen the persisted database and let the regular scheduler recover
	// an overdue check. Replaying the earlier result must be harmless.
	_, err = s.Pool.ExecContext(ctx, "UPDATE watchers SET next_run_at='2000-01-01 00:00:00.000000000+00:00'")
	sqltest.Require(t, err)
	s.Close()
	s, err = sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer s.Close()
	sqltest.Require(t, s.Migrate(ctx))
	svc = &watchers.Service{Host: h, Store: s}
	sqltest.Require(t, svc.Check().Run(ctx, time.Now()))
	sqltest.Require(t, svc.Check().Run(ctx, time.Now()))
	if h.calls != 5 || h.seen != "3" {
		t.Fatalf("recovered %d calls, last input %q", h.calls, h.seen)
	}
	assert(1, "5")
	if !errors.Is(s.FinishWatcher(ctx, w, r), record.ErrConflict) {
		t.Fatal("accepted replay")
	}
	assert(1, "5")
	w = read()
	if _, err = svc.Run(ctx, w, "manual", 0); err == nil || h.calls != 5 {
		t.Fatal("overlap", err, h.calls)
	}
	task, err := s.Claim(ctx, "worker", time.Minute)
	sqltest.Require(t, err)
	if !task.ConnectorFollowup() || task.InteractiveChat() || !task.ApprovalSubject().Exec || task.CommandSource != "watcher" || task.Text != w.Prompt || !strings.Contains(string(task.WatcherEvidence), "external [redacted]") {
		t.Fatalf("bad wake %+v", task)
	}
	sqltest.Require(t, s.FinishResearch(ctx, task, "update", "changed"))
	sqltest.Require(t, s.Tick(ctx, time.Now().Add(time.Second)))
	messages, err := s.Messages(ctx, w.SessionID, 10)
	sqltest.Require(t, err)
	if len(messages) != 1 || messages[0].Text != "update" {
		t.Fatal(messages)
	}
}

func TestWatcherFailuresAndLimits(t *testing.T) {
	s, ctx, svc, h, w := scriptFixture(t)
	h.stdout = "{}"
	if _, err := svc.Run(ctx, w, "baseline", 1); err == nil {
		t.Fatal("invalid baseline")
	}
	if _, err := s.Watcher(ctx, w.SessionID, w.ID); !errors.Is(err, record.ErrNotFound) {
		t.Fatal(err)
	}
	h.stdout = `{"status":"silent"}`
	_, err := svc.Run(ctx, w, "baseline", 1)
	sqltest.Require(t, err)
	for i := range 55 {
		w, err = s.Watcher(ctx, w.SessionID, w.ID)
		sqltest.Require(t, err)
		h.stdout = "invalid"
		if i%5 == 4 && i < 50 {
			h.stdout = `{"status":"silent"}`
		}
		if !w.Enabled {
			t.Fatal("disabled early", i)
		}
		_, err = svc.Run(ctx, w, "manual", 0)
		sqltest.Require(t, err)
	}
	w, err = s.Watcher(ctx, w.SessionID, w.ID)
	sqltest.Require(t, err)
	if w.Enabled || w.Failures != 5 || w.NextRunAt != nil {
		t.Fatal(w)
	}
	runs, err := s.WatcherRuns(ctx, w.SessionID, w.ID)
	sqltest.Require(t, err)
	if len(runs) != 50 || runs[0].Status != "failed" || runs[0].Seq <= runs[1].Seq {
		t.Fatal(len(runs))
	}
	for range 2 {
		sqltest.Require(t, s.Tick(ctx, time.Now().Add(time.Second)))
	}
	messages, err := s.Messages(ctx, w.SessionID, 10)
	sqltest.Require(t, err)
	if len(messages) != 1 || !strings.Contains(messages[0].Text, w.Name) || !strings.Contains(messages[0].Text, w.DisabledReason) {
		t.Fatal(messages, w)
	}
	sqltest.Require(t, s.DeleteWatcher(ctx, w.SessionID, w.ID, w.Revision))
	var n int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM watcher_runs").Scan(&n))
	if n != 0 {
		t.Fatal(n)
	}
}

func TestWatcherDenyAndPause(t *testing.T) {
	s, ctx, svc, h, w := scriptFixture(t)
	_, err := svc.Run(ctx, w, "baseline", 1)
	sqltest.Require(t, err)
	w, err = s.Watcher(ctx, w.SessionID, w.ID)
	sqltest.Require(t, err)
	h.block = make(chan struct{})
	done := make(chan error, 1)
	go func() { _, err := svc.Run(ctx, w, "manual", 0); done <- err }()
	select {
	case <-h.block:
	case <-time.After(time.Second):
		t.Fatal("not running")
	}
	if _, err := svc.Run(ctx, w, "dry_run", 0); !errors.Is(err, record.ErrConflict) {
		t.Fatal(err)
	}
	sqltest.Require(t, s.SetExecPermission(ctx, p.RuleChange{Revision: 1, Mode: p.Deny}))
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("not stopped")
	}
	sqltest.Require(t, s.SetExecPermission(ctx, p.RuleChange{Revision: 2, Mode: p.Ask}))
	w, err = s.Watcher(ctx, w.SessionID, w.ID)
	sqltest.Require(t, err)
	if w.Enabled || w.NextRunAt != nil {
		t.Fatal("revived")
	}
	sqltest.Require(t, s.SetWatcherEnabled(ctx, w.SessionID, w.ID, w.Revision, true))
	sqltest.Require(t, s.SetSettings(ctx, w.SessionID, work.Settings{Followups: false}))
	due, err := s.DueWatchers(ctx, time.Now().Add(2*time.Hour))
	sqltest.Require(t, err)
	if len(due) != 0 {
		t.Fatal("paused")
	}
}

func TestWatcherArchiveDeleteAndReset(t *testing.T) {
	s, ctx, svc, h, w := scriptFixture(t)
	side, err := s.CreateSession(ctx, chat.SessionInput{Kind: chat.SessionSideChat, Title: "side"})
	sqltest.Require(t, err)
	w.SessionID = side.ID
	w.Authorization = w.Binding()
	_, err = svc.Run(ctx, w, "baseline", 1)
	sqltest.Require(t, err)
	archived := true
	_, err = s.ChangeSession(ctx, side.ID, chat.SessionChange{Archived: &archived})
	sqltest.Require(t, err)
	sqltest.Require(t, svc.Check().Run(ctx, time.Now().Add(time.Hour)))
	if h.calls != 1 {
		t.Fatal("archived ran")
	}
	_, cursor, err := s.Watchers(ctx, "")
	sqltest.Require(t, err)
	sqltest.Require(t, s.DeleteSession(ctx, side.ID))
	events, err := s.WatcherEvents(ctx, cursor)
	sqltest.Require(t, err)
	if len(events) != 1 || events[0].ID != w.ID {
		t.Fatal(events)
	}
	var n int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM watchers)+(SELECT count(*) FROM watcher_runs)").Scan(&n))
	if n != 2 {
		t.Fatal(n)
	}
	main, err := s.PrimarySession(ctx)
	sqltest.Require(t, err)
	w.SessionID = main.ID
	for i := range 21 {
		w.ID = fmt.Sprint(i)
		w.Authorization = w.Binding()
		_, err = svc.Run(ctx, w, "baseline", 1)
		if i < 20 {
			sqltest.Require(t, err)
		} else if !errors.Is(err, record.ErrConflict) {
			t.Fatal(err)
		}
	}
	sqltest.Require(t, s.ResetUserState(ctx))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM watchers)+(SELECT count(*) FROM watcher_runs)").Scan(&n))
	if n != 0 {
		t.Fatal(n)
	}
}

func TestWatcherRestoreAndFollowup(t *testing.T) {
	s, ctx, svc, h, w := scriptFixture(t)
	_, err := svc.Run(ctx, w, "baseline", 1)
	sqltest.Require(t, err)
	path := filepath.Join(t.TempDir(), "restored.sqlite")
	_, err = s.Pool.ExecContext(ctx, "VACUUM INTO ?", path)
	sqltest.Require(t, err)
	restored, err := sqlite.Open(ctx, path, policies.New())
	sqltest.Require(t, err)
	defer restored.Close()
	sqltest.Require(t, restored.Migrate(ctx))
	svc.Store = restored
	saved, err := restored.Watcher(ctx, w.SessionID, w.ID)
	sqltest.Require(t, err)
	if saved.Script != w.Script || !saved.Authorized() {
		t.Fatal("lost snapshot")
	}
	_, err = svc.Run(ctx, saved, "manual", 0)
	sqltest.Require(t, err)
	records, err := restored.WatcherRuns(ctx, w.SessionID, w.ID)
	sqltest.Require(t, err)
	if h.seen != "1" || len(records) != 2 {
		t.Fatal("lost state or runs", h.seen, len(records))
	}
	var calls atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Messages []struct{ Role, Content string }
			Tools    []struct{ Function struct{ Name string } }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		for _, spec := range req.Tools {
			if spec.Function.Name == "process.exec" {
				t.Error("exec exposed to watcher work")
			}
		}
		prompt, observation := false, false
		for _, m := range req.Messages {
			if m.Role == "user" && m.Content == w.Prompt {
				prompt = true
			}
			if m.Role == "user" && strings.Contains(m.Content, "external") && !strings.Contains(m.Content, w.Prompt) {
				observation = true
			}
		}
		if !prompt || !observation {
			t.Errorf("separate prompt=%v evidence=%v", prompt, observation)
		}
		out.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(out).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": `{"deliver":true,"text":"changed","reason":"observed"}`}}}})
	}))
	defer fixture.Close()
	run, stop := context.WithTimeout(ctx, 10*time.Second)
	worker := sqltest.NewRuntime(restored, inference.Config{Endpoint: fixture.URL, Model: "fixture"}, nil, nil, nil, nil)
	done := make(chan error, 1)
	go func() { done <- worker.Run(run) }()
	defer func() { stop(); sqltest.Require(t, <-done) }()
	for {
		var phase, reason string
		sqltest.Require(t, restored.Pool.QueryRowContext(ctx, "SELECT phase,coalesce(terminal_reason,'') FROM work_items WHERE work_id=(SELECT wake_work_id FROM watchers)").Scan(&phase, &reason))
		if phase == "terminal" && reason == "" {
			break
		}
		if phase == "terminal" || run.Err() != nil {
			t.Fatalf("phase %s reason %s calls %d", phase, reason, calls.Load())
		}
		time.Sleep(15 * time.Millisecond)
	}
	sqltest.Require(t, restored.Tick(ctx, time.Now().Add(time.Minute)))
	messages, err := restored.Messages(ctx, w.SessionID, 10)
	sqltest.Require(t, err)
	if calls.Load() != 1 || len(messages) != 1 || messages[0].Text != "changed" {
		t.Fatal(calls.Load(), messages)
	}
}
