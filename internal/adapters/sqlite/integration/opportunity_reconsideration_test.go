package integration_test

import (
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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestR9IndependentReconsiderMatrixAndConcurrentDelivery(t *testing.T) {
	for _, initial := range []string{"suppressed", "stale", "expired", "pending", "delivered"} {
		t.Run(initial, func(t *testing.T) {
			s, ctx, w, p := proactiveFixture(t)
			offer := proactiveOffer(p)
			acceptLegacyDelivery(t, s)
			sel := proactivitydata.Selection{Keys: []string{"study:compare"}, Reason: "useful"}
			firstSel := sel
			if initial == "suppressed" {
				firstSel.Keys = nil
			}
			if initial == "pending" {
				later := time.Now().Add(30 * time.Minute)
				offer.Opportunities[0].NotBefore = &later
			}
			sqltest.Require(t, s.FinishProactivity(ctx, w, p, offer, firstSel))
			if initial == "delivered" {
				sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now().Add(time.Second)))
			}
			if initial == "expired" {
				sqltest.Require(t, s.Tick(ctx, time.Now().Add(2*time.Hour)))
			}
			id := proactiveMessage(t, s, w.SessionID, "New evidence: please compare again using the revised plan.", time.Now())
			if initial == "stale" {
				// A research epoch change is still hard stale, whereas a new
				// message alone is now assessed by the current-context reviewer.
				sqltest.Require(t, s.SetSettings(ctx, w.SessionID, workdata.Settings{Followups: false, TimeZone: "UTC"}))
				sqltest.Require(t, s.SetSettings(ctx, w.SessionID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
				sqltest.Require(t, s.DispatchProactiveDelivery(ctx, time.Now().Add(time.Second)))
			}
			var before string
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM proactivity_opportunities`).Scan(&before))
			if before != initial {
				t.Fatalf("fixture state %s != %s", before, initial)
			}
			sqltest.Require(t, s.TickProactivityAt(ctx, []string{"fixture"}, time.Now().Add(4*time.Hour)))
			next, err := s.Claim(ctx, "reconsider", time.Minute)
			sqltest.Require(t, err)
			packet, err := s.ProactivePacket(ctx, next)
			sqltest.Require(t, err)
			offer = proactiveOffer(packet)
			offer.Opportunities[0].Text = "Revised plan comparison"
			offer.Opportunities[0].Evidence = []proactivitydata.Citation{{MessageID: id, Quote: "please compare again using the revised plan."}}
			var wg sync.WaitGroup
			results := make(chan error, 8)
			for i := 0; i < 8; i++ {
				wg.Add(1)
				go func() { defer wg.Done(); results <- s.FinishProactivity(ctx, next, packet, offer, sel) }()
			}
			wg.Wait()
			close(results)
			successes := 0
			for err := range results {
				if err == nil {
					successes++
				} else if !errors.Is(err, job.ErrLease) {
					t.Fatal(err)
				}
			}
			if successes != 1 {
				t.Fatalf("%d concurrent finishes succeeded", successes)
			}
			results = make(chan error, 8)
			for i := 0; i < 8; i++ {
				wg.Add(1)
				go func() { defer wg.Done(); results <- s.DispatchProactiveDelivery(ctx, time.Now().Add(time.Minute)) }()
			}
			wg.Wait()
			close(results)
			for err := range results {
				sqltest.Require(t, err)
			}
			messages, err := s.Messages(ctx, w.SessionID, 100)
			sqltest.Require(t, err)
			want := 3
			if initial == "pending" {
				want = 2
			}
			if len(messages) != want {
				t.Fatalf("%s message count %d want %d", initial, len(messages), want)
			}
			var rowCount int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM deliveries`).Scan(&rowCount))
			if rowCount != 1 {
				t.Fatalf("outbox duplicated: %d", rowCount)
			}
			if initial == "pending" {
				var draft string
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT draft FROM proactivity_opportunities`).Scan(&draft))
				if draft == "Revised plan comparison" {
					t.Fatal("pending overwritten")
				}
			}
			if initial == "delivered" && messages[1].Text == "Revised plan comparison" {
				t.Fatal("delivered outcome overwritten")
			}
		})
	}
}

func TestR9IndependentPrivateCancelAndNormalCancelHTTP(t *testing.T) {
	s, ctx, w, _ := proactiveFixture(t)
	instance := httptest.NewServer(server.New(s, server.Config{}))
	defer instance.Close()
	for _, suffix := range []string{"/api/v1/activity", "/api/v1/sessions/" + w.SessionID + "/assistant-status"} {
		response, err := instance.Client().Get(instance.URL + suffix)
		sqltest.Require(t, err)
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		sqltest.Require(t, err)
		if response.StatusCode != 200 || strings.Contains(string(body), w.ID) || strings.Contains(string(body), "proactivity") {
			t.Fatalf("private %s: %s", suffix, body)
		}
	}
	for i := 0; i < 2; i++ {
		response, err := instance.Client().Post(instance.URL+"/api/v1/work/"+w.ID+"/cancel", "application/json", strings.NewReader("{}"))
		sqltest.Require(t, err)
		response.Body.Close()
		if response.StatusCode != http.StatusNotFound {
			t.Fatal(response.StatusCode)
		}
		sqltest.Require(t, s.CancelWork(ctx, w.ID))
	}
	var count int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM chat_events e JOIN session_events se USING(event_seq) WHERE se.session_id=?1 AND e.kind='work'`, w.SessionID).Scan(&count))
	if count != 0 {
		t.Fatal("internal event leaked")
	}
	_, err := s.WorkByID(ctx, w.SessionID, w.ID)
	if !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatal("internal detail leaked", err)
	}
	normal, err := s.Submit(ctx, workdata.Submission{SessionID: w.SessionID, Text: "ordinary user work"})
	sqltest.Require(t, err)
	sqltest.ProjectCancellationActivity(t, s, ctx, normal.ID)
	response, err := instance.Client().Post(instance.URL+"/api/v1/activity/"+normal.ID+"/status", "application/json", strings.NewReader(`{"status":"stop"}`))
	sqltest.Require(t, err)
	response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatalf("activity stop returned %d", response.StatusCode)
	}
	got, err := s.WorkByID(ctx, w.SessionID, normal.ID)
	sqltest.Require(t, err)
	if got.State != "cancelled" {
		t.Fatalf("ordinary state %+v", got)
	}
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM chat_events e JOIN session_events se USING(event_seq) WHERE se.session_id=?1 AND e.kind='work'`, w.SessionID).Scan(&count))
	if count == 0 {
		t.Fatal("normal work events suppressed")
	}
}

// Reopen the native SQLite baseline and restore existing persisted work.
func TestR9IndependentDaemonSQLiteRestart(t *testing.T) {
	binary := os.Getenv("SPROUT_R9_ACCEPTANCE_BINARY")
	root := os.Getenv("SPROUT_R9_ACCEPTANCE_ROOT")
	if binary == "" || root == "" {
		t.Skip("set isolated binary and root for daemon probe")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:62809")
	sqltest.Require(t, err)
	listener.Close()
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{Followups: true, TimeZone: "UTC", QuietFrom: time.Now().UTC().Add(-time.Minute).Format("15:04"), QuietTo: time.Now().UTC().Add(time.Hour).Format("15:04")}))
	proactiveMessage(t, s, primary.ID, "Please review the plan", time.Now().Add(-time.Hour))
	// Legacy outboxes have both research:<workID> and scheduled run-ID keys.
	for _, scheduled := range []bool{false, true} {
		if scheduled {
			_, err = s.CreateTask(ctx, schedulesdata.Task{SessionID: primary.ID, Text: "legacy scheduled research", Mode: schedulesdata.TaskFollowup, Due: time.Now().Add(-time.Minute)})
			sqltest.Require(t, err)
			sqltest.Require(t, s.Tick(ctx, time.Now()))
		} else {
			_, err = s.Submit(ctx, workdata.Submission{SessionID: primary.ID, Kind: "research", Text: "legacy direct research"})
			sqltest.Require(t, err)
		}
		w, err := s.Claim(ctx, "old-outbox", time.Minute)
		sqltest.Require(t, err)
		sqltest.Require(t, s.FinishResearch(ctx, w, "obsolete research result", "old decision"))
	}
	// A real decodable final checkpoint must resume without any model call.
	_, err = s.Submit(ctx, workdata.Submission{SessionID: primary.ID, Kind: "research", Text: "legacy checkpoint"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "old-checkpoint", time.Minute)
	sqltest.Require(t, err)
	cp, err := json.Marshal(sqltest.RunFixture{Version: 1, System: "legacy system", Messages: []runagent.Item{runagent.Text("user", "legacy request")}, Final: `{"deliver":true,"text":"obsolete checkpoint result","reason":"old decision"}`})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, w, cp))
	_, err = s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, w.ID)
	sqltest.Require(t, err)
	proactiveMessage(t, s, primary.ID, "Already handled. Do not follow up.", time.Now())
	sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	_, err = s.Pool.ExecContext(ctx, `UPDATE deliveries SET next_attempt_at=?1`, common.TimeBind(time.Now().Add(-time.Second)))
	sqltest.Require(t, err)
	_, err = s.CreateTask(ctx, schedulesdata.Task{SessionID: primary.ID, Text: "Explicit ordinary reminder", Mode: schedulesdata.TaskReminder, Due: time.Now().Add(-time.Minute)})
	sqltest.Require(t, err)
	var versions int
	sqltest.Require(t, s.Migrate(ctx))
	prepareFixtureInstance(t, root)
	for run := 0; run < 2; run++ {
		home := filepath.Join(root, "state")
		sqltest.Require(t, os.MkdirAll(home, 0700))
		sqltest.Require(t, os.Chmod(home, 0700))
		log, err := os.OpenFile(filepath.Join(root, "daemon.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		sqltest.Require(t, err)
		command := exec.Command(binary, "run")
		// Allowlist prevents inherited production model/connector configuration.
		command.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "SPROUT_DATABASE_PATH=" + os.Getenv("SPROUT_TEST_DATABASE_PATH"), "SPROUT_LISTEN=127.0.0.1:62809", "SPROUT_HOME=" + home, "SPROUT_CACHE_DIR=" + filepath.Join(root, "cache"), "SPROUT_WORKSPACE_DIR=" + filepath.Join(root, "workspace")}
		command.Stdout = log
		command.Stderr = log
		sqltest.Require(t, command.Start())
		stopped := false
		stop := func() {
			if !stopped {
				command.Process.Kill()
				command.Wait()
				log.Close()
				stopped = true
			}
		}
		t.Cleanup(stop)
		deadline := time.Now().Add(15 * time.Second)
		ready := false
		for time.Now().Before(deadline) {
			response, e := http.Get("http://127.0.0.1:62809/healthz")
			if e == nil {
				response.Body.Close()
				if response.StatusCode == 200 {
					ready = true
					break
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !ready {
			stop()
			t.Fatal("daemon not healthy")
		}
		if manifest := os.Getenv("SPROUT_R9_ASSET_MANIFEST"); manifest != "" {
			raw, err := os.ReadFile(manifest)
			sqltest.Require(t, err)
			var expected map[string]string
			sqltest.Require(t, json.Unmarshal(raw, &expected))
			actual := map[string]string{}
			for name, want := range expected {
				path := name
				if name == "index.html" {
					path = ""
				}
				response, err := http.Get("http://127.0.0.1:62809/" + path)
				sqltest.Require(t, err)
				body, err := io.ReadAll(response.Body)
				response.Body.Close()
				sqltest.Require(t, err)
				got := fmt.Sprintf("%x", sha256.Sum256(body))
				if response.StatusCode != 200 || got != want {
					t.Fatalf("asset %s: HTTP %d hash %s expected %s", name, response.StatusCode, got, want)
				}
				actual[name] = got
			}
			raw, err = json.MarshalIndent(actual, "", "  ")
			sqltest.Require(t, err)
			sqltest.Require(t, os.WriteFile(filepath.Join(root, "candidate-http-assets.json"), raw, 0600))
			t.Logf("HTTP assets verified: %d", len(actual))
		}
		deadline = time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			var completed int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM work_items WHERE work_id=?1 AND status='completed'`, w.ID).Scan(&completed))
			var delivered int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM deliveries WHERE status='delivered'`).Scan(&delivered))
			if completed == 1 && delivered == 1 {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		var checkpointState string
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT status FROM work_items WHERE work_id=?1`, w.ID).Scan(&checkpointState))
		if checkpointState != "completed" {
			stop()
			t.Fatalf("checkpoint failed to recover: %s", checkpointState)
		}
		var snapshots int
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM research_contexts WHERE work_id=?1`, w.ID).Scan(&snapshots))
		if snapshots != 0 {
			stop()
			t.Fatal("old final checkpoint silently rebound to new evidence")
		}
		t.Logf("restart %d: old final checkpoint completed without rebinding", run)
		time.Sleep(1200 * time.Millisecond)
		messages, err := s.Messages(ctx, primary.ID, 100)
		sqltest.Require(t, err)
		if len(messages) != 3 || messages[2].Text != "Explicit ordinary reminder" {
			stop()
			t.Fatalf("restart %d messages %+v", run, messages)
		}
		var expired int
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM deliveries WHERE status='expired'`).Scan(&expired))
		if expired != 2 {
			stop()
			t.Fatalf("legacy outboxes expired %d", expired)
		}
		stop()
	}
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&versions))
	if versions != common.SchemaVersion {
		t.Fatal(versions)
	}
	listener, err = net.Listen("tcp", "127.0.0.1:62809")
	sqltest.Require(t, err)
	listener.Close()
}
