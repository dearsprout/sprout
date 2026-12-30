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
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

// A resolved packet contains model-visible survivors, whereas observation
// admission must remember every source ID already observed, including omitted
// failures. Expiry alone must not make one of those old IDs look new.
func TestRound14IndependentReducedPacketExpiryDoesNotReobserve(t *testing.T) {
	for _, allFailed := range []bool{false, true} {
		name := "partial_failure"
		if allFailed {
			name = "all_failed"
		}
		t.Run(name, func(t *testing.T) {
			f := newResolutionFixture(t, false)
			f.s.SetConnectorResearch(f.plans, func(_ context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
				if allFailed || a.AccountID == f.job.AccountID {
					return connectorcontract.SyncAuthorization{}, connectorcontract.ErrUnavailable
				}
				return a, nil
			})
			resolved, err := resolveAfterTransientRetries(t, f)
			sqltest.Require(t, err)
			sqltest.Require(t, f.s.FinishProactivity(f.ctx, f.work, resolved, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "No new useful outcome"}))
			_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE proactivity_checks SET checked_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-241 minutes') || '000000+00:00')`)
			sqltest.Require(t, err)
			sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
			var count int
			sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&count))
			if count != 1 {
				t.Fatalf("unchanged full fact set repeated observation: %d", count)
			}
			// Expire just the second account; no user text, permissions or source body
			// changes, and the remaining source ID was present in the original packet.
			_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE connector_research_sources SET expires_at=(strftime('%Y-%m-%d %H:%M:%f',observed_at,'+0.001 second') || '000000+00:00') WHERE account_id='second-account'`)
			sqltest.Require(t, err)
			time.Sleep(5 * time.Millisecond)
			sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
			sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&count))
			if count != 1 {
				t.Fatalf("expiry after source reduction re-admitted an already observed fact: got %d work items, want 1", count)
			}
			page := f.page
			page.Cursor = "independent-fresh-version"
			page.Observations = []connectorcontract.SyncObservation{{ID: "event1", Evidence: json.RawMessage(`{"text":"Independently observed new event details"}`)}}
			sqltest.Require(t, f.s.CommitConnectorSyncPage(f.ctx, f.claim, "events.list", "one", page, f.owner))
			sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
			sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&count))
			if count != 2 {
				t.Fatalf("genuine new source was suppressed after reduction: %d", count)
			}
		})
	}
}

func TestRound14IndependentBudgetCancellationAndWriter(t *testing.T) {
	f := newResolutionFixture(t, false)
	f.s.SetConnectorResearch(f.plans, func(context.Context, connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		return connectorcontract.SyncAuthorization{}, connectorcontract.ErrUnavailable
	})
	for attempt := 0; attempt < 2; attempt++ {
		f.work.Failures = attempt
		if _, err := f.s.ResolveProactiveSources(f.ctx, f.work, f.packet); !errors.Is(err, connectorcontract.ErrUnavailable) {
			t.Fatalf("transient attempt %d: %v", attempt+1, err)
		}
		saved, err := f.s.ProactivePacket(f.ctx, f.work)
		sqltest.Require(t, err)
		if proactivitydata.Digest(saved) != proactivitydata.Digest(f.packet) {
			t.Fatal("retry changed durable packet")
		}
	}
	f.work.Failures = 2
	entered := make(chan struct{}, 1)
	f.s.SetConnectorResearch(f.plans, func(ctx context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return connectorcontract.SyncAuthorization{}, ctx.Err()
	})
	type result struct {
		packet proactivitydata.Packet
		err    error
	}
	done := make(chan result, 1)
	start := time.Now()
	go func() { p, e := f.s.ResolveProactiveSources(f.ctx, f.work, f.packet); done <- result{p, e} }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("authorization never entered")
	}
	// Both ordinary scheduling and a foreground write must finish while the
	// authorization call is still blocked, using the same Store.
	probe, cancel := context.WithTimeout(f.ctx, 2*time.Second)
	defer cancel()
	_, err := f.s.CreateSession(probe, chatdata.SessionInput{Title: "Independent foreground write", Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	sqltest.Require(t, f.s.Tick(probe, time.Now()))
	select {
	case got := <-done:
		t.Fatalf("network ended before budget: %v", got.err)
	default:
	}
	got := <-done
	sqltest.Require(t, got.err)
	elapsed := time.Since(start)
	if elapsed < 9*time.Second || elapsed > 13*time.Second {
		t.Fatalf("two sources exceeded shared 10s budget: %s", elapsed)
	}
	if len(got.packet.ConnectorSources) != 0 || got.packet.ConnectorResolution == nil || got.packet.ConnectorResolution.Unavailable != 2 {
		t.Fatal("budget exhaustion did not omit both unavailable sources")
	}
	t.Logf("two-source total=%s; writer and normal Tick completed within 2s while authorization blocked", elapsed)
}

func TestRound14IndependentCancelledResolutionNeverCommits(t *testing.T) {
	f := newResolutionFixture(t, false)
	ctx, cancel := context.WithCancel(f.ctx)
	f.s.SetConnectorResearch(f.plans, func(context.Context, connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		cancel()
		return connectorcontract.SyncAuthorization{}, connectorcontract.ErrUnavailable
	})
	_, err := f.s.ResolveProactiveSources(ctx, f.work, f.packet)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled resolution=%v", err)
	}
	stored, err := f.s.ProactivePacket(f.ctx, f.work)
	sqltest.Require(t, err)
	if proactivitydata.Digest(stored) != proactivitydata.Digest(f.packet) {
		t.Fatal("cancelled resolution mutated durable evidence")
	}
}

func TestRound14IndependentResolvedLeaseMustRemainCurrent(t *testing.T) {
	f := newResolutionFixture(t, false)
	resolved, err := f.s.ResolveProactiveSources(f.ctx, f.work, f.packet)
	sqltest.Require(t, err)
	stale := f.work
	stale.Generation++
	if _, err = f.s.ResolveProactiveSources(f.ctx, stale, resolved); !errors.Is(err, job.ErrLease) {
		t.Fatalf("resolved fast path accepted wrong generation: %v", err)
	}
}

func TestRound14IndependentFrozenDaemonRecoveryAndAssets(t *testing.T) {
	binary, root := os.Getenv("SPROUT_R14_ACCEPTANCE_BINARY"), os.Getenv("SPROUT_R14_ACCEPTANCE_ROOT")
	if binary == "" || root == "" {
		t.Skip("set native SQLite R14 recovery candidate and independent root")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:62814")
	sqltest.Require(t, err)
	listener.Close()
	f := newConnectorPipelineFixture(t, true)
	var schema int
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `PRAGMA user_version`).Scan(&schema))
	if schema != common.SchemaVersion {
		t.Fatalf("unexpected schema %d", schema)
	}
	// This durable selected checkpoint was prepared while a synthetic connector
	// was configured. The restarted candidate has no such configuration.
	cp := f.selectedCheckpoint(t)
	sqltest.Require(t, sqltest.CommitFixture(f.s, f.ctx, f.work, cp))
	_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, f.work.ID)
	sqltest.Require(t, err)
	for _, name := range []string{"cache", "workspace", "state", "account"} {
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
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + filepath.Join(root, "account"), "SPROUT_HOME=" + filepath.Join(root, "state"), "SPROUT_DATABASE_PATH=" + os.Getenv("SPROUT_TEST_DATABASE_PATH"), "SPROUT_LISTEN=127.0.0.1:62814", "SPROUT_CACHE_DIR=" + filepath.Join(root, "cache"), "SPROUT_WORKSPACE_DIR=" + filepath.Join(root, "workspace"), "SPROUT_ROLES={main: {provider: test, model: fixture}, background: {provider: test, model: fixture}, summary: {provider: test, model: fixture}}", "SPROUT_MODEL_PROVIDERS={test: {protocol: chat_completions, base_url: '" + provider.URL + "', api_key: synthetic-only}}"}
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
	base := "http://127.0.0.1:62814"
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
	listener, err = net.Listen("tcp", "127.0.0.1:62814")
	sqltest.Require(t, err)
	listener.Close()
	write("candidate-isolation.json", map[string]any{"daemon_port": 62814, "daemon_stopped": true, "port_released": true, "model_calls": calls.Load(), "real_provider_calls": 0, "formal_database_accessed": false, "private_database": os.Getenv("SPROUT_TEST_DATABASE_PATH"), "restarts": 2, "removed_configuration_failed_closed": true, "web_assets": 20})
}

func TestRound14IndependentReducedPacketNewUserStillAdmitted(t *testing.T) {
	f := newResolutionFixture(t, false)
	f.s.SetConnectorResearch(f.plans, func(context.Context, connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		return connectorcontract.SyncAuthorization{}, connectorcontract.ErrUnavailable
	})
	p, err := resolveAfterTransientRetries(t, f)
	sqltest.Require(t, err)
	sqltest.Require(t, f.s.FinishProactivity(f.ctx, f.work, p, proactivitydata.Proposal{}, proactivitydata.Selection{Reason: "Quiet"}))
	_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE proactivity_checks SET checked_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-241 minutes') || '000000+00:00')`)
	sqltest.Require(t, err)
	proactiveMessage(t, f.s, f.owner.SessionID, "A genuine new independent user fact for my comparison.", time.Now().Add(-20*time.Minute))
	sqltest.Require(t, f.s.TickProactivity(f.ctx, []string{"fixture"}))
	var count int
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM work_items WHERE kind='proactivity'`).Scan(&count))
	if count != 2 {
		t.Fatalf("new user fact suppressed after all-source failure: %d", count)
	}
}

func TestRound14IndependentMixedHistoryAndSurvivorBinding(t *testing.T) {
	f := newResolutionFixture(t, false)
	refs, err := json.Marshal(f.packet.ConnectorSources)
	sqltest.Require(t, err)
	_, err = f.s.Pool.ExecContext(f.ctx, `INSERT INTO proactivity_opportunities(session_id,opportunity_id,work_id,evidence_json,context_sha256,status,draft,reason,expires_at,connector_sources_json) VALUES(?1,'independent-mixed-secret',?2,'[]',?3,'pending','independent-mixed-secret','mixed private facts',(strftime('%Y-%m-%d %H:%M:%f', 'now', '+1 hour') || '000000+00:00'),?4)`, f.owner.SessionID, f.work.ID, f.packet.Signature, string(refs))
	sqltest.Require(t, err)
	f.s.SetConnectorResearch(f.plans, func(_ context.Context, a connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error) {
		if a.AccountID == f.job.AccountID {
			return connectorcontract.SyncAuthorization{}, connectorcontract.ErrPermissionDenied
		}
		return a, nil
	})
	p, err := f.s.ResolveProactiveSources(f.ctx, f.work, f.packet)
	sqltest.Require(t, err)
	raw, err := json.Marshal(p)
	sqltest.Require(t, err)
	for _, forbidden := range []string{"independent-mixed-secret", "private-one-original", "private-one-history"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("omitted source leaked through mixed history: %s", forbidden)
		}
	}
	if len(p.ConnectorSources) != 1 || !strings.Contains(string(raw), "private-two-history") {
		t.Fatal("authorized survivor history was lost")
	}
	idea := sqltest.PersonalizedFixture()
	idea.Key = "independent-local-citation"
	idea.EvidenceMessageIDs = []string{f.messageID}
	idea.EvidenceConnectorIDs = nil
	idea = reviewedLegacyIdea(t, idea)
	proposal := proactivitydata.Proposal{Ideas: []ideasdata.Proposal{idea}}
	f.work = claimDaily(t, f.s, f.work)
	sqltest.Require(t, f.s.FinishIdeas(f.ctx, f.work, p, proposal, proactivitydata.Selection{IdeaKeys: []string{idea.Key}, Reason: "Independent local evidence with one observed connector"}))
	var saved []proactivitydata.ConnectorSource
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT connector_sources_json FROM ideas WHERE idea_key=?1`, idea.Key).Scan(common.JsonInto(&saved)))
	if len(saved) != 1 || saved[0].ID != p.ConnectorSources[0].ID {
		t.Fatal("output provenance did not bind exactly the surviving observed source")
	}
	if _, err = f.s.IdeaDetail(f.ctx, ideasstore.PersonalizedIdeaID(f.owner.SessionID, idea.Key)); err != nil {
		t.Fatal("survivor output not available:", err)
	}
}
