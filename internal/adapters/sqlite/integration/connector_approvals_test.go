package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

const (
	connectorGuardCredential = "synthetic-private-guard-credential"
	connectorGuardReference  = "[credential:qa-test-id]"
	connectorGuardSummary    = "Guard fixture processed the provider response."
)

func TestConnectorApprovalResumesExactInvocation(t *testing.T) {
	for _, tc := range []struct {
		name          string
		decision      string
		modeAtStart   string
		change        string
		states        []permissions.ApprovalStatus
		invocations   string
		guardDecision string
	}{
		{"allow once", permissions.AllowOnce, permissions.Ask, "", []permissions.ApprovalStatus{permissions.Pending, permissions.Approved, permissions.Consumed}, "invoked\n", ""},
		{"user denies", permissions.Deny, permissions.Ask, "", []permissions.ApprovalStatus{permissions.Pending, permissions.Denied}, "", ""},
		{"method becomes deny", permissions.AllowOnce, permissions.Ask, "deny", []permissions.ApprovalStatus{permissions.Pending, permissions.Approved, permissions.Revoked}, "", ""},
		{"default account changes", permissions.AllowOnce, permissions.Ask, "account", []permissions.ApprovalStatus{permissions.Pending, permissions.Approved, permissions.Revoked}, "", ""},
		{"fresh consent despite live allow", permissions.AllowOnce, permissions.Allow, "", []permissions.ApprovalStatus{permissions.Pending, permissions.Approved, permissions.Consumed}, "invoked\n", ""},
		{"guard releases safe result", permissions.AllowOnce, permissions.Ask, "", []permissions.ApprovalStatus{permissions.Pending, permissions.Approved, permissions.Consumed}, "invoked\n", "release"},
		{"guard withholds write result across restart", permissions.AllowOnce, permissions.Ask, "", []permissions.ApprovalStatus{permissions.Pending, permissions.Approved, permissions.Consumed}, "invoked\n", "withhold"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			const accountID = "0123456789abcdef0123456789abcdef"
			const otherAccountID = "fedcba9876543210fedcba9876543210"
			const userText = "Update the isolated connector approval fixture."
			const privateArgument = "fixture-private-argument"
			var mode atomic.Value
			mode.Store(tc.modeAtStart)
			var selected atomic.Value
			selected.Store(accountID)
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					http.Error(w, "fixture only accepts reads", http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/connectors":
					fmt.Fprint(w, `{"ok":true,"result":{"connectors":[{"id":"approval-fixture","state":"connected"}]}}`)
				case "/api/connectors/approval-fixture/accounts":
					active := selected.Load().(string)
					fmt.Fprintf(w, `{"ok":true,"result":{"accounts":[{"account_id":%q,"display_name":"Test account","is_default":%t,"connected":true},{"account_id":%q,"display_name":"Other account","is_default":%t,"connected":true}]}}`, accountID, active == accountID, otherAccountID, active == otherAccountID)
				case "/api/connectors/approval-fixture/permissions":
					if r.URL.RawQuery != "" {
						http.Error(w, "unexpected permission query", http.StatusBadRequest)
						return
					}
					current, source := mode.Load().(string), "default"
					if current == permissions.Deny {
						source = "user_override"
					}
					fmt.Fprintf(w, `{"ok":true,"result":{"sections":[{"groups":[{"methods":[{"key":"records.write","mode":%q,"mode_options":["allow","ask","deny"],"mode_source":%q}]}]}]}}`, current, source)
				case "/api/connectors/approval-fixture/scopes/records.write/status":
					active := selected.Load().(string)
					if r.URL.Query().Get("account_id") != active {
						http.Error(w, "wrong account", http.StatusBadRequest)
						return
					}
					fmt.Fprintf(w, `{"ok":true,"result":{"status":"granted","account_id":%q,"granted_scopes":["records.write"]}}`, active)
				default:
					http.NotFound(w, r)
				}
			}))
			defer gateway.Close()

			var sentinelOrigin string
			var sentinelWrites atomic.Int32
			if tc.change == "deny" {
				sentinel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodPatch || r.URL.Path != "/permissions/connectors/approval-fixture" || r.URL.RawQuery != "" {
						http.Error(w, "unexpected Sentinel request", http.StatusBadRequest)
						return
					}
					sentinelWrites.Add(1)
					var change struct {
						Connector string            `json:"connector"`
						Methods   map[string]string `json:"methods"`
						Actor     string            `json:"actor"`
					}
					if err := json.NewDecoder(r.Body).Decode(&change); err != nil || change.Connector != "approval-fixture" ||
						change.Actor != "ui" || len(change.Methods) != 1 || change.Methods["records.write"] != permissions.Deny {
						http.Error(w, "unexpected Sentinel permission change", http.StatusBadRequest)
						return
					}
					mode.Store(change.Methods["records.write"])
					w.WriteHeader(http.StatusNoContent)
				}))
				defer sentinel.Close()
				sentinelOrigin = sentinel.URL
			}
			catalog, count, guardCount := connectorApprovalCatalog(t, gateway.URL, sentinelOrigin, tc.modeAtStart == permissions.Allow, tc.guardDecision)
			workSession, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Connector approval fixture"})
			sqltest.Require(t, err)
			queued, err := s.Submit(ctx, workdata.Submission{SessionID: workSession.ID, Model: "fixture", Text: userText})
			sqltest.Require(t, err)
			sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, queued.ID))
			wantOutcome := toolresult.Outcome(toolresult.ToolCompleted)
			wantResults := int32(1)
			unknownCheckpoint := make(chan struct{})
			if tc.guardDecision == "withhold" {
				wantOutcome, wantResults = toolresult.ToolUnknown, 2
			}
			var prompts, results atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Messages []struct {
						Role, Content string
						ToolCallID    string `json:"tool_call_id"`
					}
					Tools []struct{ Function llm.Tool }
				}
				if err := sqltest.DecodeModelFixture(r.Body, &request); err != nil || !slices.ContainsFunc(request.Messages, func(m struct {
					Role, Content string
					ToolCallID    string `json:"tool_call_id"`
				}) bool {
					return m.Role == "user" && m.Content == userText
				}) {
					http.Error(w, "unexpected fixture prompt", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				last := request.Messages[len(request.Messages)-1]
				if last.Role == "user" {
					var names []string
					for _, entry := range request.Tools {
						names = append(names, entry.Function.Name)
					}
					sqltest.WriteNamespaceLoad(t, w, names, "load-connectors", "connector")
					return
				}
				if last.ToolCallID == "load-connectors" {
					loaded := discovery.LoadedToolNamespaces(last.Content)
					if len(loaded) != 1 || loaded[0] != "connector" {
						t.Errorf("connector namespace receipt invalid: %s", last.Content)
					}
					visible := false
					for _, entry := range request.Tools {
						if entry.Function.Name == "connector.invoke" {
							visible = true
						}
					}
					if !visible {
						t.Error("connector invoke schema absent after loading namespace")
					}
					prompts.Add(1)
					args := fmt.Sprintf(`{"connector_id":"approval-fixture","command":"record-update","arguments":{"text":%q}}`, privateArgument)
					sqltest.WriteToolCall(w, "update-record", "connector.invoke", args)
					return
				}
				if last.Role == "tool" {
					n := results.Add(1)
					if tc.guardDecision != "" {
						for _, message := range request.Messages {
							if strings.Contains(message.Content, connectorGuardCredential) {
								t.Error("model prompt contained the raw provider credential")
							}
						}
						checkGuardedConnectorResult(t, "model next round", last.Content, tc.guardDecision)
						checkGuardedConnectorCheckpoints(t, r.Context(), s, queued.ID, tc.guardDecision, wantOutcome)
						if tc.guardDecision == "withhold" && n == 1 {
							close(unknownCheckpoint)
							<-r.Context().Done()
							return
						}
					} else if strings.Contains(last.Content, `"driver_fixture":true`) != (tc.invocations != "") {
						t.Errorf("unexpected connector tool result: %s", last.Content)
					}
					fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Connector fixture completed."}}]}`)
					return
				}
				t.Errorf("unexpected connector fixture message: %+v", last)
				http.Error(w, "unexpected model request", 500)

			}))
			defer model.Close()
			api := httptest.NewServer(sqltest.NewSecurityHTTP(s, server.Config{Connectors: catalog}))
			defer api.Close()

			list := func() permissions.ApprovalList {
				var result permissions.ApprovalList
				connectorApprovalHTTP(t, api, http.MethodGet, "/api/v1/approvals?sessionId="+workSession.ID, "", &result)
				return result
			}
			startWorker := func() func() {
				workerCtx, cancel := context.WithCancel(ctx)
				done := make(chan error, 1)
				worker := sqltest.NewRuntime(s, inference.Config{Endpoint: model.URL, Model: "fixture"}, nil, nil, nil, catalog)
				go func() { done <- worker.Run(workerCtx) }()
				return sync.OnceFunc(func() {
					cancel()
					sqltest.Require(t, <-done)
				})
			}
			stop := startWorker()
			defer stop()
			var pending permissions.Approval
			for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				view := list()
				if len(view.Pending) == 1 {
					pending = view.Pending[0]
					break
				}
				if time.Now().After(deadline) {
					current, err := s.WorkByID(ctx, workSession.ID, queued.ID)
					sqltest.Require(t, err)
					t.Fatalf("work did not park for connector approval: state=%s history=%+v", current.State, view)
				}
			}
			stop()
			if pending.Category != permissions.Connectors || pending.WorkID != queued.ID || pending.Origin != "approval-fixture" ||
				pending.Action != "connector.invoke" || strings.Contains(pending.Summary, privateArgument) ||
				!slices.Equal(pending.AllowedDecisions, []string{permissions.AllowOnce, permissions.Deny}) ||
				results.Load() != 0 || count() != "" || guardCount() != "" {
				t.Fatalf("unexpected pending approval or dispatch: %+v, driver=%q", pending, count())
			}
			parked, err := s.WorkByID(ctx, workSession.ID, queued.ID)
			sqltest.Require(t, err)
			if parked.State != "queued" || parked.Owner != "" || parked.WaitingApprovalID != pending.ID {
				t.Fatalf("work retained a lease while awaiting approval: %+v", parked)
			}
			switch tc.change {
			case "deny":
				const path = "/api/v1/connectors/approval-fixture/permissions"
				var before, changed, readBack connectorcontract.MethodPermissionSnapshot
				connectorApprovalHTTP(t, api, http.MethodGet, path, "", &before)
				body, err := json.Marshal(connectorcontract.MethodPermissionChange{MethodID: "records.write", Mode: permissions.Deny, Revision: before.Revision})
				sqltest.Require(t, err)
				connectorApprovalHTTP(t, api, http.MethodPatch, path, string(body), &changed)
				connectorApprovalHTTP(t, api, http.MethodGet, path, "", &readBack)
				if before.Revision == "" || changed.Revision == "" || before.Revision == changed.Revision || changed.Revision != readBack.Revision ||
					len(readBack.Sections) != 1 || len(readBack.Sections[0].Groups) != 1 || len(readBack.Sections[0].Groups[0].Methods) != 1 {
					t.Fatalf("permission change did not produce a new readable revision: before=%+v changed=%+v readBack=%+v", before, changed, readBack)
				}
				method := readBack.Sections[0].Groups[0].Methods[0]
				if method.Key != "records.write" || method.Mode != permissions.Deny || method.ModeSource != "user_override" {
					t.Fatalf("daemon did not project the Sentinel refusal: %+v", method)
				}
			case "account":
				selected.Store(otherAccountID)
			}
			decision := fmt.Sprintf(`{"sessionId":%q,"revision":%d,"decision":%q}`, workSession.ID, pending.Revision, tc.decision)
			decide := func() {
				connectorApprovalHTTP(t, api, http.MethodPost, "/api/v1/approvals/"+pending.ID+"/decision", decision, nil)
			}
			decide()
			stopResumed := startWorker()
			defer stopResumed()
			stopActive := stopResumed
			if tc.guardDecision == "withhold" {
				select {
				case <-unknownCheckpoint:
				case <-time.After(8 * time.Second):
					t.Fatal("the guarded write did not reach the next model request")
				}
				stopResumed()
				// The stopped worker no longer renews this lease. Expire it to
				// exercise recovery without waiting for the full production TTL.
				_, err := s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1`, queued.ID)
				sqltest.Require(t, err)
				stopActive = startWorker()
				defer stopActive()
			}
			for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				work, err := s.WorkByID(ctx, workSession.ID, queued.ID)
				sqltest.Require(t, err)
				if work.State == "completed" {
					break
				}
				if work.State == "failed" || time.Now().After(deadline) {
					t.Fatalf("work did not resume cleanly: state=%s", work.State)
				}
			}
			decide()
			stopActive()
			if got := count(); got != tc.invocations || prompts.Load() != 1 || results.Load() != wantResults {
				t.Fatalf("driver=%q, want %q, model prompts/results=%d/%d", got, tc.invocations, prompts.Load(), results.Load())
			}
			if tc.guardDecision != "" {
				if got := guardCount(); got != "guarded\n" {
					t.Fatalf("guard invocations=%q, want exactly one", got)
				}
				var status toolresult.Outcome
				var result string
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT outputs.status, outputs.output_text
					FROM tool_outputs outputs JOIN chat_events events ON events.event_seq=outputs.event_seq
					WHERE events.request_id=?1 AND outputs.tool_execution_id=?2`,
					queued.ID, transaction.ToolIdentity(queued.ID, "update-record", 2)).Scan(&status, &result))
				if status != wantOutcome {
					t.Fatalf("connector tool outcome %q, want %q", status, wantOutcome)
				}
				checkGuardedConnectorResult(t, "persisted tool output", result, tc.guardDecision)
			}
			if tc.change == "deny" && sentinelWrites.Load() != 1 {
				t.Fatalf("permission edit made %d Sentinel writes; want 1", sentinelWrites.Load())
			}
			final := list()
			if len(final.Pending) != 0 || len(final.Recent) != 1 || final.Recent[0].ID != pending.ID || final.Recent[0].Status != tc.states[len(tc.states)-1] {
				t.Fatalf("unexpected final approval view: %+v", final)
			}
			events, err := s.Events(ctx, workSession.ID, 0, 100)
			sqltest.Require(t, err)
			var statuses []permissions.ApprovalStatus
			for _, event := range events {
				if tc.guardDecision != "" && (strings.Contains(sqltest.EventMessage(t, event).Text, connectorGuardCredential) ||
					strings.Contains(string(event.Data), connectorGuardCredential)) {
					t.Error("session event contained the raw provider credential")
				}
				if event.Type == "approval.updated" {
					var approval permissions.Approval
					sqltest.Require(t, json.Unmarshal(event.Data, &approval))
					if approval.ID != pending.ID || strings.Contains(string(event.Data), privateArgument) {
						t.Fatalf("unexpected approval event: %s", event.Data)
					}
					statuses = append(statuses, approval.Status)
				}
			}
			if !slices.Equal(statuses, tc.states) {
				t.Fatalf("approval status updates = %v, want %v", statuses, tc.states)
			}
		})
	}
}

func checkGuardedConnectorResult(t *testing.T, location, content, decision string) {
	t.Helper()
	var result map[string]any
	if strings.Contains(content, connectorGuardCredential) || json.Unmarshal([]byte(content), &result) != nil {
		t.Errorf("%s contained an unsafe or invalid result", location)
		return
	}
	if decision == "release" {
		if len(result) != 2 || result["summary"] != connectorGuardSummary || result["credential_ref"] != connectorGuardReference {
			t.Errorf("%s did not contain exactly the guarded summary and opaque reference", location)
		}
		return
	}
	message, ok := result["error"].(string)
	if !ok || len(result) != 1 || !strings.Contains(message, "outcome is unknown") {
		t.Errorf("%s did not report the withheld write as uncertain", location)
	}
}

func checkGuardedConnectorCheckpoints(t *testing.T, ctx context.Context, s *sqlite.Store, id, decision string, outcome toolresult.Outcome) {
	t.Helper()
	raw, err := common.ReadResume(ctx, s.Pool, id)
	sqltest.Require(t, err)
	payload, err := json.Marshal(raw.Items)
	sqltest.Require(t, err)
	execution := string(payload)
	var restart, stored string
	if err := s.Pool.QueryRowContext(ctx, `SELECT r.payload_json, x.checkpoint_json
        FROM work_executions x JOIN restart_checkpoints r ON r.work_id=x.work_id
        WHERE x.work_id=?1 AND r.recovery_kind='local_work'`, id).Scan(&restart, &stored); err != nil {
		t.Errorf("read connector checkpoints: %v", err)
		return
	}
	if restart != stored || strings.Contains(stored, connectorGuardCredential) || strings.Contains(stored, `"messages":`) {
		t.Error("restart cursor must reference the same guarded log")
	}
	var leaks int
	if err := s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM run_items WHERE run_id=? AND instr(item_json,?)>0", id, connectorGuardCredential).Scan(&leaks); err != nil || leaks != 0 {
		t.Error("unguarded result in log", err)
	}
	cp, err := sqltest.ReadTrace(raw)
	if strings.Contains(execution, connectorGuardCredential) || err != nil || len(cp.Messages) == 0 {
		t.Fatal("native run contained an unsafe or invalid result", err)
	}
	last := cp.Messages[len(cp.Messages)-1]
	if last.Role != "tool" || last.CallID() != "update-record" || last.ToolOutcome != outcome || cp.ToolInFlight != "" {
		t.Error("native run did not retain the settled tool state")
	}
	checkGuardedConnectorResult(t, "native run", last.Text(), decision)
}

func connectorApprovalCatalog(t *testing.T, origin, sentinelOrigin string, fresh bool, guardDecision string) (*connector.Catalog, func() string, func() string) {
	t.Helper()
	dir := t.TempDir()
	sqltest.Require(t, os.WriteFile(filepath.Join(dir, "connector.yaml"), []byte(`id: approval-fixture
title: Approval fixture
description: Test connector with no external effects
require_auth: true
`), 0600))
	manifest := `version: 1
connector: approval-fixture
multi_account:
  backend: fixture
cli:
  binary: approval-fixture
actions:
  write:
    default: allow
    label: Write
    methods:
      records.write:
        label: Update test record
        requires_scopes: [records.write]
`
	if fresh {
		manifest += "        approval_policy: fresh_consent_only\n"
	}
	var guard string
	driverOutput := `{"driver_fixture":true}`
	if guardDecision != "" {
		manifest += "        response_guard: verification_codes\n"
		driverOutput = `{"driver_fixture":true,"credential":"` + connectorGuardCredential + `"}`
		guard = filepath.Join(dir, "response-guard")
		guardOutput := `{"decision":"withhold"}`
		if guardDecision == "release" {
			guardOutput = `{"decision":"release","result":{"summary":"` + connectorGuardSummary +
				`","credential_ref":"` + connectorGuardReference + `"}}`
		}
		sqltest.Require(t, os.WriteFile(guard, []byte(`#!/bin/sh
set -eu
wire="$(/bin/cat)"
case "$wire" in *'"version":1'*) ;; *) exit 2;; esac
case "$wire" in *'"connector":"approval-fixture"'*) ;; *) exit 2;; esac
case "$wire" in *'"method":"records.write"'*) ;; *) exit 2;; esac
case "$wire" in *'"guard":"verification_codes"'*) ;; *) exit 2;; esac
case "$wire" in *'"result":{'*'"credential":"`+connectorGuardCredential+`"'*) ;; *) exit 2;; esac
printf 'guarded\n' >> "$0.calls"
printf '%s\n' '`+guardOutput+`'
`), 0700))
	}
	manifest += "commands:\n  record-update: records.write\n"
	sqltest.Require(t, os.WriteFile(filepath.Join(dir, "manifest.yaml"), []byte(manifest), 0600))
	driver := filepath.Join(dir, "driver")
	sqltest.Require(t, os.WriteFile(driver, []byte(`#!/bin/sh
set -eu
/bin/cat >/dev/null
printf 'invoked\n' >> invocation-count
printf '%s\n' '`+driverOutput+`'
`), 0700))
	catalog, err := connector.LoadCatalog(connector.Settings{
		Directory: dir, Origin: origin, SentinelOrigin: sentinelOrigin, Executor: driver, ResponseGuardExecutor: guard,
	})
	sqltest.Require(t, err)
	readLog := func(path string) string {
		data, err := os.ReadFile(path)
		if !errors.Is(err, os.ErrNotExist) {
			sqltest.Require(t, err)
		}
		return string(data)
	}
	return catalog, func() string { return readLog(filepath.Join(dir, "invocation-count")) },
		func() string { return readLog(filepath.Join(dir, "response-guard.calls")) }
}

func connectorApprovalHTTP(t *testing.T, api *httptest.Server, method, path, body string, result any) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, api.URL+path, strings.NewReader(body))
	sqltest.Require(t, err)
	request.Header.Set("Content-Type", "application/json")
	response, err := api.Client().Do(request)
	sqltest.Require(t, err)
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	sqltest.Require(t, err)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("%s %s: %d %s", method, path, response.StatusCode, data)
	}
	if result != nil {
		sqltest.Require(t, json.Unmarshal(data, result))
	}
}
