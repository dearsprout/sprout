package integration_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestR11IndependentBackgroundClaimMatrix(t *testing.T) {
	for _, activeKind := range []string{feeddata.WorkKind, feeddata.TopicPlanWorkKind, proactivitydata.WorkKind} {
		for _, pendingKind := range []string{feeddata.WorkKind, feeddata.TopicPlanWorkKind, proactivitydata.WorkKind} {
			t.Run(activeKind+"_blocks_"+pendingKind, func(t *testing.T) {
				s, ctx := sqltest.Database(t)
				primary, err := s.EnsurePrimarySession(ctx)
				sqltest.Require(t, err)
				add := func(kind string) workdata.Work {
					var w workdata.Work
					sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
						return transaction.Submit(ctx, tx, workdata.Submission{ID: recorderr.NewID(), SessionID: primary.ID, Kind: kind, Text: "Independent background", Model: "fixture"}, &w)
					}))
					return w
				}
				first := add(activeKind)
				active, err := s.Claim(ctx, "first", time.Minute)
				sqltest.Require(t, err)
				if active.ID != first.ID {
					t.Fatal("wrong initial work")
				}
				pending := add(pendingKind)
				_, err = s.Pool.ExecContext(ctx, `UPDATE work_items SET priority=10000 WHERE work_id=?1`, pending.ID)
				sqltest.Require(t, err)
				if _, err = s.Claim(ctx, "must-stay-free", time.Minute); !errors.Is(err, job.ErrNoWork) {
					t.Fatalf("second background claimed while %s active: %v", activeKind, err)
				}
				chat, err := s.Submit(ctx, workdata.Submission{SessionID: primary.ID, Kind: "chat", Text: "Foreground response", Model: "fixture"})
				sqltest.Require(t, err)
				foreground, err := s.Claim(ctx, "foreground", time.Minute)
				sqltest.Require(t, err)
				if foreground.ID != chat.ID {
					t.Fatal("background consumed foreground capacity")
				}
				sqltest.Require(t, s.Finish(ctx, foreground, "Done", ""))
				sqltest.Require(t, s.CancelWork(ctx, active.ID))
				next, err := s.Claim(ctx, "next", time.Minute)
				sqltest.Require(t, err)
				if next.ID != pending.ID {
					t.Fatal("waiting background did not resume after cancellation")
				}
			})
		}
	}
}

func TestR11IndependentCurrentFeedSources(t *testing.T) {
	for _, change := range []string{"unchanged", "new_empty_memory_source", "refusal", "delete", "goal", "primary", "generic"} {
		t.Run(change, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			primary, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			messageID := proactiveMessage(t, s, primary.ID, "I want a local drawing practice guide.", time.Now().Add(-time.Hour))
			goal, err := s.CreateGoal(ctx, primary.ID, goalsdata.Creation{Body: "Learn drawing"})
			sqltest.Require(t, err)
			w := r10IndependentFeedCheckpoint(t, s, primary.ID, false)
			switch change {
			case "new_empty_memory_source":
				s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) { return proactivitydata.UserContext{}, nil })
			case "refusal":
				proactiveMessage(t, s, primary.ID, "Do not prepare drawing guides anymore.", time.Now())
			case "delete":
				sqltest.Require(t, s.DeleteMessage(ctx, primary.ID, messageID))
			case "goal":
				status := goalsdata.Completed
				_, err = s.UpdateGoal(ctx, primary.ID, goal.ID, goalsdata.Change{Revision: goal.Revision, Status: &status})
				sqltest.Require(t, err)
			case "primary":
				_, err = s.Pool.ExecContext(ctx, `UPDATE session_settings SET is_primary=false WHERE session_id=?1`, primary.ID)
				sqltest.Require(t, err)
			case "generic":
				sqltest.Require(t, s.SaveDesk(ctx, w, feeddata.Desk{Plan: json.RawMessage(`{"instruction":"Generic evergreen draft"}`)}))
				proactiveMessage(t, s, primary.ID, "Changed personal preference", time.Now())
			}
			finishErr := s.Finish(ctx, w, `{"drafts":[{"title":"A prepared explanation","body":"A useful complete explanation.","why":"Fits the saved brief"}]}`, "")
			if change == "generic" {
				if !errors.Is(finishErr, recorderr.ErrInvalid) {
					t.Fatalf("unbound feed checkpoint accepted: %v", finishErr)
				}
			} else {
				sqltest.Require(t, finishErr)
			}
			var posts int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_posts WHERE feed_work_id=?1`, w.ID).Scan(&posts))
			want := 0
			if change == "unchanged" || change == "new_empty_memory_source" || change == "refusal" || change == "delete" {
				want = 1
			}
			if posts != want {
				t.Fatalf("%s published %d want %d", change, posts, want)
			}
		})
	}
}

func TestR11IndependentPreparationCancellationAndFiniteFailure(t *testing.T) {
	for _, mode := range []string{"parent", "lease", "failures"} {
		t.Run(mode, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			primary, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
			s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
				return proactivitydata.UserContext{Memory: "Prefer complete quiet writing exercises."}, nil
			})
			setObservationMorning(t, s)
			sqltest.Require(t, s.TickProactivity(ctx, []string{"fixture"}))
			var workID string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT work_id FROM proactivity_checks WHERE session_id=?1`, primary.ID).Scan(&workID))
			started, cancelled := make(chan struct{}, 4), make(chan struct{}, 4)
			var calls atomic.Int32
			fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				started <- struct{}{}
				if mode == "failures" {
					http.Error(w, "synthetic failure", 503)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(200)
				w.(http.Flusher).Flush()
				<-r.Context().Done()
				cancelled <- struct{}{}
			}))
			defer fixture.Close()
			runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: fixture.URL, Model: "fixture"}, nil, nil, nil, nil)
			runCtx, cancel := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() { done <- runtime.Run(runCtx) }()
			defer func() { cancel(); <-done }()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("preparation did not begin")
			}
			if mode == "parent" {
				cancel()
			}
			if mode == "lease" {
				sqltest.Require(t, s.CancelWork(ctx, workID))
			}
			if mode != "failures" {
				select {
				case <-cancelled:
				case <-time.After(7 * time.Second):
					t.Fatal("provider continued after parent/lease cancellation")
				}
			}
			if mode == "failures" {
				deadline := time.Now().Add(8 * time.Second)
				previous := 0
				terminal := ""
				for time.Now().Before(deadline) {
					var failures int
					sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT w.status,x.failed_attempt_count FROM work_items w JOIN work_executions x USING(work_id) WHERE w.work_id=?1`, workID).Scan(&terminal, &failures))
					if terminal == "failed" {
						break
					}
					if failures > previous {
						previous = failures
						_, err = s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, workID)
						sqltest.Require(t, err)
					}
					time.Sleep(50 * time.Millisecond)
				}
				if terminal != "failed" || calls.Load() != 3 {
					t.Fatal("retry bound changed", terminal, calls.Load())
				}
				sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(29*time.Minute)))
				var count int
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&count))
				if count != 1 {
					t.Fatal("retry admitted before model backoff elapsed")
				}
			}
			var checkpoint []byte
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT (SELECT payload_json FROM work_records WHERE work_id=?1 AND domain IN ('observation','conversation'))`, workID).Scan(&checkpoint))
			if len(checkpoint) != 0 && string(checkpoint) != "null" {
				var saved struct {
					Version   int                        `json:"version"`
					Packet    proactivitydata.Packet     `json:"packet"`
					Proposal  *proactivitydata.Proposal  `json:"proposal"`
					Selection *proactivitydata.Selection `json:"selection"`
				}
				sqltest.Require(t, json.Unmarshal(checkpoint, &saved))
				if saved.Proposal != nil || saved.Selection != nil {
					t.Fatal("partial preparation or selection became checkpoint")
				}
				research := saved.Packet.CapabilityResearch
				if saved.Version != 1 || saved.Packet.SessionID != primary.ID || research == nil || research.Status != "complete" || research.SessionID != primary.ID || len(research.Queries) != 0 || len(research.Documents) != 0 {
					t.Fatal("unexpected pre-preparation checkpoint")
				}
			}
			for _, table := range []string{"ideas", "deliveries", "session_events"} {
				var count int
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&count))
				if count != 0 {
					t.Fatal("failure/cancellation leaked output", table, count)
				}
			}
		})
	}
}

func TestR11IndependentDaemonLongPreparationAndRestart(t *testing.T) {
	binary, root := os.Getenv("SPROUT_R11_ACCEPTANCE_BINARY"), os.Getenv("SPROUT_R11_ACCEPTANCE_ROOT")
	if binary == "" || root == "" {
		t.Skip("set frozen R11 candidate and isolated root")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:62811")
	sqltest.Require(t, err)
	listener.Close()
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	home := filepath.Join(root, "state")
	for _, p := range []string{home, filepath.Join(root, "cache"), filepath.Join(root, "workspace")} {
		sqltest.Require(t, os.MkdirAll(p, 0700))
	}
	sqltest.Require(t, os.Chmod(home, 0700))
	assistant := prepareFixtureInstance(t, root)
	memory := "我喜欢写短篇小说，开头容易卡住，希望有可反复使用的写作练习。不要催促或提醒。"
	sqltest.Require(t, os.WriteFile(filepath.Join(assistant, "MEMORY.md"), []byte(memory), 0600))
	// Seed a persisted background packet exactly matching the daemon's documents.
	s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) { return proactivitydata.UserContext{Memory: memory}, nil })
	sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	var calls atomic.Int32
	var prepared proactivitydata.Packet
	var packetMu sync.Mutex
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := sqltest.DecodeModelFixture(r.Body, &input); err != nil {
			t.Error(err)
			http.Error(w, "bad request", 400)
			return
		}
		var body string
		for _, m := range input.Messages {
			if m.Role == "user" {
				body = m.Content
			}
		}
		call := calls.Add(1)
		var result any
		if call == 1 {
			packetMu.Lock()
			if err := json.Unmarshal([]byte(body), &prepared); err != nil {
				packetMu.Unlock()
				t.Error(err)
				return
			}
			if prepared.UserContext == nil || prepared.UserContext.Memory != memory || len(prepared.Messages) != 0 {
				t.Error("not the intended memory-only packet")
			}
			packetMu.Unlock()
			select {
			case <-time.After(46 * time.Second):
			case <-r.Context().Done():
				t.Error("prepare still terminated before 46 seconds")
				return
			}
			idea := r10IndependentIdea("markdown")
			idea.EvidenceMessageIDs = nil
			idea.EvidenceContext = &ideasdata.ContextEvidence{Version: prepared.UserContext.Version, Quote: "我喜欢写短篇小说"}
			result = proactivitydata.Proposal{Ideas: []ideasdata.Proposal{idea}}
		} else {
			var reviewed struct {
				Packet proactivitydata.Packet `json:"packet"`
			}
			if err := json.Unmarshal([]byte(body), &reviewed); err != nil {
				t.Error(err)
			}
			packetMu.Lock()
			if proactivitydata.Digest(prepared) != proactivitydata.Digest(reviewed.Packet) {
				t.Error("selector saw a different private packet")
			}
			packetMu.Unlock()
			result = proactivitydata.Selection{IdeaKeys: []string{"independent-markdown"}, Reason: "Complete useful local document"}
		}
		raw, _ := json.Marshal(result)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": string(raw)}}}})
	}))
	defer fixture.Close()
	setObservationMorning(t, s)
	sqltest.Require(t, s.TickProactivity(ctx, []string{"fixture"}))
	var workID string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT work_id FROM proactivity_checks WHERE session_id=?1`, primary.ID).Scan(&workID))
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "SPROUT_DATABASE_PATH=" + os.Getenv("SPROUT_TEST_DATABASE_PATH"), "SPROUT_LISTEN=127.0.0.1:62811", "SPROUT_HOME=" + home, "SPROUT_CACHE_DIR=" + filepath.Join(root, "cache"), "SPROUT_WORKSPACE_DIR=" + filepath.Join(root, "workspace"), "SPROUT_ROLES={main: {provider: test, model: fixture}, background: {provider: test, model: fixture}, summary: {provider: test, model: fixture}}", "SPROUT_MODEL_PROVIDERS={test: {protocol: chat_completions, base_url: '" + fixture.URL + "', api_key: synthetic-only}}"}
	raw, _ := json.MarshalIndent(env, "", "  ")
	sqltest.Require(t, os.WriteFile(filepath.Join(root, "environment.json"), raw, 0600))
	client := &http.Client{Timeout: 3 * time.Second}
	base := "http://127.0.0.1:62811"
	var firstCheckpoint []byte
	var staleFeedID string
	for run := 0; run < 2; run++ {
		log, e := os.OpenFile(filepath.Join(root, "daemon.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		sqltest.Require(t, e)
		cmd := exec.Command(binary, "run")
		cmd.Env = env
		cmd.Stdout = log
		cmd.Stderr = log
		sqltest.Require(t, cmd.Start())
		stopped := false
		stop := func() {
			if !stopped {
				cmd.Process.Kill()
				cmd.Wait()
				log.Close()
				stopped = true
			}
		}
		t.Cleanup(stop)
		deadline := time.Now().Add(10 * time.Second)
		healthy := false
		for time.Now().Before(deadline) {
			res, e := client.Get(base + "/healthz")
			if e == nil {
				res.Body.Close()
				if res.StatusCode == 200 {
					healthy = true
					break
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !healthy {
			t.Fatal("R11 daemon did not start")
		}
		deadline = time.Now().Add(65 * time.Second)
		status := ""
		for time.Now().Before(deadline) {
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM work_items WHERE work_id=?1`, workID).Scan(&status))
			if status == "completed" || status == "failed" {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if status != "completed" || calls.Load() != 2 {
			t.Fatal("long preparation/selection failed", status, calls.Load())
		}
		var checkpoint []byte
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT (SELECT payload_json FROM work_records WHERE work_id=?1 AND domain IN ('observation','conversation'))`, workID).Scan(&checkpoint))
		if run == 0 {
			firstCheckpoint = checkpoint
		} else if !bytes.Equal(firstCheckpoint, checkpoint) {
			t.Fatal("restart changed durable selected checkpoint")
		}
		var cp map[string]json.RawMessage
		sqltest.Require(t, json.Unmarshal(checkpoint, &cp))
		if cp["proposal"] == nil || cp["selection"] == nil {
			t.Fatal("pipeline stages were not durable")
		}
		if run == 0 {
			sqltest.Require(t, os.WriteFile(filepath.Join(root, "memory-only-durable-checkpoint.json"), checkpoint, 0600))
		}
		for _, table := range []string{"messages", "deliveries"} {
			var count int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&count))
			want := 0
			if run == 1 && table == "messages" {
				want = 2
			}
			if count != want {
				t.Fatal("memory-only pipeline interrupted user", table, count)
			}
		}
		if run == 1 {
			deadline = time.Now().Add(8 * time.Second)
			feedState := ""
			for time.Now().Before(deadline) {
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM work_items WHERE work_id=?1`, staleFeedID).Scan(&feedState))
				if feedState == "completed" {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			if feedState != "completed" {
				t.Fatal("saved final feed did not recover", feedState)
			}
			var count int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_posts WHERE feed_work_id=?1`, staleFeedID).Scan(&count))
			if count != 0 {
				t.Fatal("contradicted feed final published during daemon recovery")
			}
		}
		var appsCount int
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM session_settings WHERE kind='app'`).Scan(&appsCount))
		if appsCount != 0 {
			t.Fatal("unconfirmed memory-only idea created a app")
		}
		res, e := client.Get(base + "/api/v1/ideas")
		sqltest.Require(t, e)
		var catalog []ideasdata.Summary
		sqltest.Require(t, json.NewDecoder(res.Body).Decode(&catalog))
		res.Body.Close()
		if res.StatusCode != 200 || len(catalog) != 2 {
			t.Fatal("catalog lost persisted memory-only card", res.StatusCode, catalog)
		}
		if manifest := os.Getenv("SPROUT_R11_ASSET_MANIFEST"); manifest != "" {
			raw, e := os.ReadFile(manifest)
			sqltest.Require(t, e)
			var expected map[string]string
			sqltest.Require(t, json.Unmarshal(raw, &expected))
			if len(expected) != 20 {
				t.Fatal("manifest asset count")
			}
			actual := map[string]string{}
			for name, want := range expected {
				path := name
				if name == "index.html" {
					path = ""
				}
				res, e := client.Get(base + "/" + path)
				sqltest.Require(t, e)
				body, e := io.ReadAll(res.Body)
				res.Body.Close()
				sqltest.Require(t, e)
				got := fmt.Sprintf("%x", sha256.Sum256(body))
				if res.StatusCode != 200 || got != want {
					t.Fatal("formal asset changed", name)
				}
				actual[name] = got
			}
			raw, _ = json.MarshalIndent(actual, "", "  ")
			sqltest.Require(t, os.WriteFile(filepath.Join(root, "candidate-http-assets.json"), raw, 0600))
		}
		t.Logf("daemon run %d: 46-second preparation completed, selector used same packet, persisted card only, no chat/app, two calls total", run)
		stop()
		if run == 0 {
			proactiveMessage(t, s, primary.ID, "I want drawing recommendations.", time.Now().Add(-time.Hour))
			w := r10IndependentFeedCheckpoint(t, s, primary.ID, false)
			staleFeedID = w.ID
			proactiveMessage(t, s, primary.ID, "Do not recommend drawing content anymore.", time.Now())
			_, err = s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, w.ID)
			sqltest.Require(t, err)
		}
	}
	listener, err = net.Listen("tcp", "127.0.0.1:62811")
	sqltest.Require(t, err)
	listener.Close()
}

// The fixture database is populated before the process under test starts.
func prepareFixtureInstance(t *testing.T, root string) string {
	t.Helper()
	const id = "0123456789abcdef0123456789abcdef"
	state := filepath.Join(root, "state")
	assistant := filepath.Join(root, "workspace", id)
	sqltest.Require(t, os.MkdirAll(state, 0700))
	sqltest.Require(t, os.MkdirAll(assistant, 0700))
	sqltest.Require(t, os.WriteFile(filepath.Join(state, "instance-id"), []byte(id), 0600))
	return assistant
}
