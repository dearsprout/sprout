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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Independent acceptance deliberately pauses the live authorization boundary.
// Fixtures are synthetic; database(t) allocates and owns a disposable database.
func TestRound13IndependentLateAuthorization(t *testing.T) {
	for _, action := range []string{"checkpoint", "finish", "catalog", "detail", "activation", "delivery"} {
		for _, change := range []string{"ownerABA", "removedPlan", "newContent", "accountGeneration"} {
			t.Run(action+"/"+change, func(t *testing.T) {
				f := newConnectorPipelineFixture(t, false)
				if action == "finish" {
					f.work = claimDaily(t, f.s, f.work)
				}
				published := action != "checkpoint" && action != "finish"
				if published {
					f.finish(t)
				}
				id := ideasstore.PersonalizedIdeaID(f.owner.SessionID, f.proposal.Ideas[0].Key)
				entered, release := make(chan struct{}, 1), make(chan struct{})
				var once sync.Once
				unblock := func() { once.Do(func() { close(release) }) }
				defer unblock()
				f.s.SetConnectorResearch([]string{f.job.Plan}, func(ctx context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
					select {
					case entered <- struct{}{}:
					default:
					}
					select {
					case <-release:
						return a, nil
					case <-ctx.Done():
						return connectorcontract.SyncAuthorization{}, ctx.Err()
					}
				})
				result := make(chan error, 1)
				go func() {
					var err error
					switch action {
					case "checkpoint":
						err = f.s.ValidateProactiveSources(f.ctx, f.work, f.packet)
					case "finish":
						err = f.s.FinishIdeas(f.ctx, f.work, f.packet, f.proposal, f.selection)
					case "catalog":
						var list []ideasdata.Summary
						list, err = f.s.IdeaCatalog(f.ctx)
						for _, item := range list {
							if item.ID == id {
								err = fmt.Errorf("late catalog exposed invalidated private source")
							}
						}
					case "detail":
						_, err = f.s.IdeaDetail(f.ctx, id)
					case "activation":
						_, err = f.s.ExecuteIdea(f.ctx, id, ideasdata.ExecuteInput{SessionID: f.owner.SessionID, RequestID: recorderr.NewID(), Mode: ideasdata.Full})
					case "delivery":
						err = f.s.DispatchProactiveDelivery(f.ctx, time.Now())
					}
					result <- err
				}()
				select {
				case <-entered:
				case <-time.After(3 * time.Second):
					t.Fatal("authorization not entered")
				}
				// None of these writes can wait for a slow external authorization call.
				local, cancel := context.WithTimeout(f.ctx, 2*time.Second)
				defer cancel()
				switch change {
				case "ownerABA":
					_, err := f.s.Pool.ExecContext(local, `UPDATE session_settings SET settings_json=json_set(settings_json,'$.followups',json('false')) WHERE session_id=?1`, f.owner.SessionID)
					sqltest.Require(t, err)
					_, err = f.s.Pool.ExecContext(local, `UPDATE session_settings SET settings_json=json_set(settings_json,'$.followups',json('true')) WHERE session_id=?1`, f.owner.SessionID)
					sqltest.Require(t, err)
				case "removedPlan":
					f.s.SetConnectorResearch(nil, nil)
				case "newContent":
					page := f.page
					page.Cursor = "changed"
					page.Observations = []connectorcontract.SyncObservation{{ID: "event1", Evidence: json.RawMessage(`{"text":"independent late replacement"}`)}}
					sqltest.Require(t, f.s.CommitConnectorSyncPage(local, f.claim, "events.list", "one", page, f.owner))
				case "accountGeneration":
					sqltest.Require(t, f.s.FinishConnectorSync(local, f.claim, "complete"))
					job := f.job
					job.Generation++
					job.Plan = strings.Repeat("c", 64)
					sqltest.Require(t, f.s.ConfigureConnectorSync(local, []connectorcontract.SyncJob{job}))
				}
				// Also exercise the global writer while all authorization I/O is paused.
				_, err := f.s.CreateSession(local, chatdata.SessionInput{Title: "Independent foreground progress", Kind: chatdata.SessionSideChat})
				sqltest.Require(t, err)
				unblock()
				select {
				case err = <-result:
					switch action {
					case "checkpoint", "finish", "delivery":
						if !errors.Is(err, connectorcontract.ErrPermissionDenied) {
							t.Fatalf("invalidated source accepted: %v", err)
						}
					case "detail", "activation":
						if !errors.Is(err, recorderr.ErrNotFound) {
							t.Fatalf("invalidated private content accepted: %v", err)
						}
					default:
						sqltest.Require(t, err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("authorization did not settle")
				}
				if f.messages(t) != 0 {
					t.Fatal("late response delivered private message")
				}
				var n int
				sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM idea_executions`).Scan(&n))
				if n != 0 {
					t.Fatal("late response created activated app")
				}
				if !published {
					sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT (SELECT count(*) FROM ideas)+(SELECT count(*) FROM proactivity_opportunities)`).Scan(&n))
					if n != 0 {
						t.Fatal("late completion persisted derived output")
					}
				}
			})
		}
	}
}

func TestRound13IndependentSlowCatalogPoolAndWriter(t *testing.T) {
	f := newConnectorPipelineFixture(t, false)
	f.finish(t)
	// Opening the same disposable database with four connections makes connection
	// retention observable without relying on the host's pool size.
	dsn := os.Getenv("SPROUT_TEST_DATABASE_PATH")
	s, err := sqlite.Open(f.ctx, dsn, policies.New())
	sqltest.Require(t, err)
	defer s.Close()
	s.Pool.SetMaxOpenConns(4)
	entered := make(chan struct{}, 12)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	s.SetConnectorResearch([]string{f.job.Plan}, func(ctx context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		entered <- struct{}{}
		select {
		case <-release:
			return a, nil
		case <-ctx.Done():
			return connectorcontract.SyncAuthorization{}, ctx.Err()
		}
	})
	done := make(chan error, 12)
	for range 12 {
		go func() { _, e := s.IdeaCatalog(f.ctx); done <- e }()
	}
	for range 12 {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("slow authorization retained database connections")
		}
	}
	local, cancel := context.WithTimeout(f.ctx, 2*time.Second)
	defer cancel()
	_, err = s.CreateSession(local, chatdata.SessionInput{Title: "Foreground while twelve catalogs await gateway", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Tick(local, time.Now()))
	unblock()
	for range 12 {
		sqltest.Require(t, <-done)
	}
}

func TestRound13IndependentAllObservedSourcesAreBound(t *testing.T) {
	// The model cites only a user message. Both private sources admitted
	// before preparation must remain attached to all unpublished outputs.
	f := newConnectorPipelineFixture(t, true, connectorcontract.SyncObservation{ID: "event2", Evidence: json.RawMessage(`{"text":"independent other private source"}`)})
	f.work = claimDaily(t, f.s, f.work)
	sqltest.Require(t, f.s.FinishIdeas(f.ctx, f.work, f.packet, f.proposal, f.selection))
	for _, table := range []string{"ideas", "proactivity_opportunities"} {
		var refs []proactivitydata.ConnectorSource
		sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT connector_sources_json FROM `+table).Scan(common.JsonInto(&refs)))
		if len(refs) != 2 {
			t.Fatalf("%s retained %d of two observed sources", table, len(refs))
		}
	}
	f.allowed.Store(false)
	f.assertResearchIsolation(t)
	f.assertRevokedIdea(t)
}

func TestRound13IndependentExpiryAloneDoesNotAdmitObservation(t *testing.T) {
	f := newConnectorPipelineFixture(t, true)
	sqltest.Require(t, f.s.FinishProactivity(f.ctx, f.work, f.packet, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "Nothing new to send"}))
	_, err := f.s.Pool.ExecContext(f.ctx, `UPDATE proactivity_checks SET checked_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-241 minutes') || '000000+00:00') WHERE session_id=?1`, f.owner.SessionID)
	sqltest.Require(t, err)
	// The same wall-clock checkpoint with a still-valid source has no new input.
	sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
	var count int
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&count))
	if count != 1 {
		t.Fatalf("clock alone created work: %d", count)
	}
	// Move only expiration into the past, without changing protected content,
	// user input, permission, observed_at, latest pointer or the admitted work.
	_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE connector_research_sources SET expires_at=(strftime('%Y-%m-%d %H:%M:%f',observed_at,'+0.001 second') || '000000+00:00')`)
	sqltest.Require(t, err)
	time.Sleep(5 * time.Millisecond)
	sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&count))
	if count != 1 {
		t.Fatalf("expiry without a new fact admitted an observation: work count=%d, want=1", count)
	}
}

func TestRound13IndependentFrozenDaemonRecoveryAndAssets(t *testing.T) {
	binary, root := os.Getenv("SPROUT_R13_ACCEPTANCE_BINARY"), os.Getenv("SPROUT_R13_ACCEPTANCE_ROOT")
	if binary == "" || root == "" {
		t.Skip("set native SQLite R13 recovery candidate and independent root")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:62813")
	sqltest.Require(t, err)
	listener.Close()
	f := newConnectorPipelineFixture(t, false)
	// This durable selected checkpoint was prepared while a synthetic connector
	// was configured. The restarted candidate has no such configuration.
	cp := f.selectedCheckpoint(t)
	sqltest.Require(t, sqltest.CommitFixture(f.s, f.ctx, f.work, cp))
	_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, f.work.ID)
	sqltest.Require(t, err)
	for _, name := range []string{"cache", "workspace", "state"} {
		sqltest.Require(t, os.MkdirAll(filepath.Join(root, name), 0700))
	}
	prepareFixtureInstance(t, root)
	// Clean environment, no credentials, gateway, real provider, browser or auth
	// material inherited. An explicit loopback fixture catches any model escape.
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "unexpected model invocation", 503)
	}))
	defer provider.Close()
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "SPROUT_HOME=" + filepath.Join(root, "state"), "SPROUT_DATABASE_PATH=" + os.Getenv("SPROUT_TEST_DATABASE_PATH"), "SPROUT_LISTEN=127.0.0.1:62813", "SPROUT_CACHE_DIR=" + filepath.Join(root, "cache"), "SPROUT_WORKSPACE_DIR=" + filepath.Join(root, "workspace"), "SPROUT_ROLES={main: {provider: test, model: fixture}, background: {provider: test, model: fixture}, summary: {provider: test, model: fixture}}", "SPROUT_MODEL_PROVIDERS={test: {protocol: chat_completions, base_url: '" + provider.URL + "', api_key: synthetic-only}}"}
	write := func(name string, v any) {
		raw, e := json.MarshalIndent(v, "", "  ")
		sqltest.Require(t, e)
		sqltest.Require(t, os.WriteFile(filepath.Join(root, name), raw, 0600))
	}
	write("environment.json", env)
	manifest, err := os.ReadFile(filepath.Join(root, "formal-web-assets.json"))
	sqltest.Require(t, err)
	expected := map[string]string{}
	sqltest.Require(t, json.Unmarshal(manifest, &expected))
	if len(expected) != 20 {
		t.Fatal("expected 20 original Web assets")
	}
	client := &http.Client{Timeout: 2 * time.Second}
	base := "http://127.0.0.1:62813"
	var settled []byte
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
				cmd.Process.Signal(os.Interrupt)
				done := make(chan error, 1)
				go func() { done <- cmd.Wait() }()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					cmd.Process.Kill()
					<-done
				}
				log.Close()
				stopped = true
			}
		}
		t.Cleanup(stop)
		healthy := false
		deadline := time.Now().Add(12 * time.Second)
		for time.Now().Before(deadline) {
			res, e := client.Get(base + "/healthz")
			if e == nil {
				res.Body.Close()
				if res.StatusCode == 200 {
					healthy = true
					break
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !healthy {
			t.Fatal("candidate health failed")
		}
		status, failure := "", ""
		deadline = time.Now().Add(12 * time.Second)
		for time.Now().Before(deadline) {
			sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT status,COALESCE(terminal_reason,'') FROM work_items JOIN work_executions USING(work_id) WHERE work_id=?1`, f.work.ID).Scan(&status, &failure))
			if status == "completed" || status == "failed" {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if status != "failed" || !strings.Contains(failure, "connector research no longer available") || calls.Load() != 0 {
			t.Fatalf("restore status=%s failure=%q modelCalls=%d", status, failure, calls.Load())
		}
		var current []byte
		sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT payload_json FROM work_records WHERE work_id=?1 AND domain IN ('observation','conversation')`, f.work.ID).Scan(&current))
		if run == 0 {
			settled = current
			sqltest.Require(t, os.WriteFile(filepath.Join(root, "revoked-selected-checkpoint.json"), current, 0600))
		} else if !bytes.Equal(settled, current) {
			t.Fatal("restart changed terminal checkpoint")
		}
		var privateRows int
		sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT (SELECT count(*) FROM ideas)+(SELECT count(*) FROM proactivity_opportunities)+(SELECT count(*) FROM deliveries)`).Scan(&privateRows))
		if privateRows != 0 {
			t.Fatal("removed configuration restored private outputs")
		}
		response, e := client.Get(base + "/api/v1/activity")
		sqltest.Require(t, e)
		visible, e := io.ReadAll(response.Body)
		response.Body.Close()
		sqltest.Require(t, e)
		if response.StatusCode != http.StatusOK || !json.Valid(visible) || strings.Contains(string(visible), f.work.ID) || strings.Contains(string(visible), proactivitydata.WorkKind) {
			t.Fatalf("activity HTTP leaked private research or rejected the native candidate: HTTP %d %s", response.StatusCode, visible)
		}
		removed, e := client.Get(base + "/api/v1/sessions/" + f.owner.SessionID + "/work")
		sqltest.Require(t, e)
		removed.Body.Close()
		if removed.StatusCode != http.StatusNotFound {
			t.Fatalf("removed public work route returned %d", removed.StatusCode)
		}
		actual := map[string]string{}
		for name, want := range expected {
			path := name
			if name == "index.html" {
				path = ""
			}
			res, e := client.Get(base + "/" + path)
			sqltest.Require(t, e)
			raw, e := io.ReadAll(res.Body)
			res.Body.Close()
			sqltest.Require(t, e)
			hash := fmt.Sprintf("%x", sha256.Sum256(raw))
			if res.StatusCode != 200 || hash != want {
				t.Fatalf("asset mismatch %s", name)
			}
			actual[name] = hash
		}
		write("candidate-http-assets.json", actual)
		t.Logf("candidate run %d: revoked selected checkpoint terminal; zero model calls or derived outputs; private HTTP hidden; 20 assets match", run+1)
		stop()
	}
	listener, err = net.Listen("tcp", "127.0.0.1:62813")
	sqltest.Require(t, err)
	listener.Close()
	write("candidate-isolation.json", map[string]any{"daemon_port": 62813, "daemon_stopped": true, "port_released": true, "model_calls": calls.Load(), "real_provider_calls": 0, "formal_database_accessed": false, "private_database": os.Getenv("SPROUT_TEST_DATABASE_PATH"), "restarts": 2, "removed_configuration_failed_closed": true, "web_assets": 20})
}

func TestRound13IndependentRestartRenewalAndNewFact(t *testing.T) {
	f := newConnectorPipelineFixture(t, false)
	sqltest.Require(t, f.s.FinishProactivity(f.ctx, f.work, f.packet, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "Observed without output"}))
	_, err := f.s.Pool.ExecContext(f.ctx, `UPDATE proactivity_checks SET checked_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-241 minutes') || '000000+00:00') WHERE session_id=?1`, f.owner.SessionID)
	sqltest.Require(t, err)
	reopened, err := sqlite.Open(f.ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	reopened.SetConnectorResearch([]string{f.job.Plan}, func(_ context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		return a, nil
	})
	count := func(want int) {
		t.Helper()
		var n int
		sqltest.Require(t, reopened.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&n))
		if n != want {
			t.Fatalf("work count=%d want=%d", n, want)
		}
	}
	sqltest.Require(t, reopened.TickProactivity(f.ctx, []string{"fixture"}))
	count(1)
	page := f.page
	page.Cursor = "renewed"
	sqltest.Require(t, reopened.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "one", page, f.owner))
	sqltest.Require(t, reopened.TickProactivity(f.ctx, []string{"fixture"}))
	count(1)
	page.Cursor = "fresh-content"
	page.Observations = []connectorcontract.SyncObservation{{ID: "event1", Evidence: json.RawMessage(`{"text":"a new independent concrete event after restart"}`)}}
	sqltest.Require(t, reopened.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "renewed", page, f.owner))
	sqltest.Require(t, reopened.TickProactivity(f.ctx, []string{"fixture"}))
	count(2)
	work, err := reopened.Claim(f.ctx, "independent-restart", time.Minute)
	sqltest.Require(t, err)
	p, err := reopened.ProactivePacket(f.ctx, work)
	sqltest.Require(t, err)
	if len(p.ConnectorSources) != 1 || p.ConnectorSources[0].ID == f.packet.ConnectorSources[0].ID {
		t.Fatal("fresh fact lost its independent observation")
	}
	sqltest.Require(t, reopened.FinishProactivity(f.ctx, work, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "New fact seen"}))
}

func TestRound13IndependentCompletedReceiptAfterRestartAndRevocation(t *testing.T) {
	f := newConnectorPipelineFixture(t, false)
	f.finish(t)
	id := ideasstore.PersonalizedIdeaID(f.owner.SessionID, f.proposal.Ideas[0].Key)
	input := ideasdata.ExecuteInput{SessionID: f.owner.SessionID, RequestID: recorderr.NewID(), Mode: ideasdata.Full}
	first, err := f.s.ExecuteIdea(f.ctx, id, input)
	sqltest.Require(t, err)
	reopened, err := sqlite.Open(f.ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	// No connector config is carried into the new process/store.
	replay, err := reopened.ExecuteIdea(f.ctx, id, input)
	sqltest.Require(t, err)
	if replay.ID != first.ID || replay.App.ID != first.App.ID || replay.UserMessageID != first.UserMessageID || replay.AssistantMessageID != first.AssistantMessageID {
		t.Fatal("restart lost original receipt identity")
	}
	fresh := input
	fresh.RequestID = recorderr.NewID()
	if _, err = reopened.ExecuteIdea(f.ctx, id, fresh); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("new request without authorization=%v", err)
	}
	wrong := input
	wrong.SessionID = recorderr.NewID()
	if _, err = reopened.ExecuteIdea(f.ctx, id, wrong); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("cross-session request ID reuse=%v", err)
	}
	var count int
	sqltest.Require(t, reopened.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM idea_executions`).Scan(&count))
	if count != 1 {
		t.Fatal("receipt recovery recreated execution")
	}
	artifacts, err := reopened.Artifacts(f.ctx, first.App.ID)
	sqltest.Require(t, err)
	if len(artifacts) == 0 {
		t.Fatal("completed result vanished after revocation")
	}
}

func TestRound13IndependentDeliverySnapshotReplacedWhileAuthorizing(t *testing.T) {
	f := newConnectorPipelineFixture(t, false)
	f.finish(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var enteredOnce sync.Once
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	f.s.SetConnectorResearch([]string{f.job.Plan}, func(ctx context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		enteredOnce.Do(func() { close(entered) })
		select {
		case <-release:
			return a, nil
		case <-ctx.Done():
			return connectorcontract.SyncAuthorization{}, ctx.Err()
		}
	})
	done := make(chan error, 1)
	go func() { done <- f.s.DispatchProactiveDelivery(f.ctx, time.Now()) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("authorization did not start")
	}
	// Simulate a second worker replacing a pending payload before this worker's
	// authorization returns. Neither the stale nor the unverified new text sends.
	_, err := f.s.Pool.ExecContext(f.ctx, `UPDATE deliveries SET payload_json=json_set(payload_json,'$.text',json('"independent replacement"')) WHERE status='pending'`)
	sqltest.Require(t, err)
	unblock()
	if err := <-done; !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("replaced payload review returned %v", err)
	}
	if f.messages(t) != 0 {
		t.Fatal("dispatcher delivered a payload different from its checked snapshot")
	}
	var status, text string
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT status,payload_json->>'text' FROM deliveries`).Scan(&status, &text))
	if status != "expired" || text != "independent replacement" {
		t.Fatalf("replacement was overwritten or not safely terminated: state=%s text=%q", status, text)
	}
}
