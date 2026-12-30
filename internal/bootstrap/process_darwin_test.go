package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	hostexec "github.com/dearsprout/sprout/internal/adapters/exec/host"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/settings"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	productsecurity "github.com/dearsprout/sprout/internal/features/safeguards"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	security "github.com/dearsprout/sprout/internal/security/review"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	httpserver "github.com/dearsprout/sprout/internal/transport/http"
)

// Only the chat and approval models are scripted. Real run admission, approval parking,
// Seatbelt execution, receipt delivery and revocation use an isolated store.
func TestExecInteractiveApproval(t *testing.T) {
	t.Run("disk", func(t *testing.T) {
		testExecInteractiveApproval(t, []string{"df -h /", "du -hd 1 ~", "du -sh workspace", "du -hd 1 workspace"}, []string{"Filesystem", "Documents", "stdout", "workspace"})
	})
	t.Run("workspace", func(t *testing.T) {
		testExecInteractiveApproval(t, []string{"mkdir -p workspace/notes", "touch workspace/notes/auto", "sleep 0.1", "uname -a"}, []string{`"exitCode":0`, `"exitCode":0`, `"exitCode":0`, "Darwin"})
	})
}

type processStartObserver struct {
	*sqlite.Store
	callID  string
	started atomic.Bool
}

func (s *processStartObserver) StartProcess(ctx context.Context, work workdata.Work, owner hostport.Owner, call tool.Call, start func(context.Context) error) error {
	err := s.Store.StartProcess(ctx, work, owner, call, start)
	if err == nil && call.ID == s.callID {
		s.started.Store(true)
	}
	return err
}

func testExecInteractiveApproval(t *testing.T, initial, expected []string) {
	s, ctx := sqltest.Database(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	sqltest.Require(t, err)
	cfg := hostexec.Config{Instance: filepath.Join(root, "instance"), UserHome: root, AssistantHome: filepath.Join(root, "shared", "assistant"), StateDir: filepath.Join(root, "instance", "state"), Supervisor: filepath.Join(root, "program", "sprout")}
	if b, e := exec.Command("go", "build", "-o", cfg.Supervisor, "../../cmd/sprout").CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	const prefix, suffix = ": '/", "' && ls | cat"
	longCommand := prefix + strings.Repeat("&", 32768-len(prefix)-len(suffix)) + suffix
	commands := append(initial, "cat ./test | cat # review", longCommand, "touch ./approved && true # review", "sleep 30 | cat # review")
	observer := &processStartObserver{Store: s, callID: fmt.Sprintf("run%d", len(commands)-1)}
	service, _, closeHost, err := startProcessHost(ctx, observer, cfg)
	sqltest.Require(t, err)
	defer closeHost()
	sqltest.Require(t, os.WriteFile(filepath.Join(cfg.AssistantHome, "test"), []byte("isolated"), 0600))
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, os.Mkdir(filepath.Join(root, "Documents"), 0700))

	automatic := len(initial)
	var reviews atomic.Int32
	var reviewedLong atomic.Bool
	reviewer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ State string }
		reviews.Add(1)
		var in permissions.UserReview
		if json.NewDecoder(r.Body).Decode(&request) != nil || json.Unmarshal([]byte(request.State), &in) != nil || len(in.Conversation) != 1 || in.Conversation[0].Text != "分析磁盘占用" {
			t.Error("invalid user review")
			http.Error(w, "invalid", 400)
			return
		}
		var operation struct {
			Raw string `json:"命令原文"`
		}
		if json.Unmarshal([]byte(in.Operation), &operation) == nil && operation.Raw == longCommand {
			reviewedLong.Store(true)
		}
		if strings.Contains(in.Operation, "du -hd 1 ~") {
			fmt.Fprint(w, `{"model":"fixture","answers":{"review":{"type":"choice","choice":"allow","probabilities":{"allow":1,"deny":0,"ask_user":0}}}}`)
		} else {
			fmt.Fprint(w, `{"model":"fixture","answers":{"review":{"type":"choice","choice":"ask_user","probabilities":{"allow":0,"deny":0,"ask_user":1}}}}`)
		}
	}))
	defer reviewer.Close()
	var options settings.Options
	options.Home, options.Security = root, security.DefaultSecurityConfig()
	options.Security.Approval.Model.Enabled, options.Security.Approval.Model.Service = true, "fixture"
	options.Security.Services["fixture"] = security.ModelServiceConfig{Concurrency: 1, BaseURL: reviewer.URL, Model: "fixture", Protocol: "systemone"}
	_, reviewers, err := settings.SecurityServices(options, nil, productsecurity.Policies{}, s, nil, nil)
	sqltest.Require(t, err)
	dispatch := approval.NewConfiguredDispatcher(s, reviewers, options.Security.Approval)
	var rounds atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string
				Content any
			}
		}
		if err := sqltest.DecodeModelFixture(r.Body, &body); err != nil || len(body.Messages) == 0 {
			http.Error(w, "invalid request", 400)
			return
		}
		i := int(rounds.Add(1)) - 1
		if i > 0 && i <= automatic {
			last := body.Messages[len(body.Messages)-1]
			value := fmt.Sprint(last.Content)
			if last.Role != "tool" || !strings.Contains(value, expected[i-1]) {
				t.Errorf("step %d tool result: %.300s", i, value)
			}
		}
		if i >= len(commands) {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"检查已结束。"}}]}`)
			return
		}
		args, _ := json.Marshal(map[string]string{"command": commands[i]})
		fmt.Fprintf(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"run%d","type":"function","function":{"name":"process__exec","arguments":%q}}]}}]}`, i, args)
	}))
	defer server.Close()
	work, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "分析磁盘占用", Model: "test"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, work.ID))
	runtime := sqltest.NewRuntimeWithAuthorizer(s, inference.Config{Endpoint: server.URL, Model: "test"}, nil, nil, nil, nil, dispatch, toolspkg.WithProcessControls(service))
	run, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- runtime.Run(run) }()
	defer func() { cancel(); sqltest.Require(t, <-done) }()
	wait := func(what string, ready func() bool) {
		t.Helper()
		for until := time.Now().Add(8 * time.Second); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
			if ready() {
				return
			}
		}
		current, _ := s.WorkByID(ctx, session.ID, work.ID)
		t.Fatalf("waiting for %s, rounds=%d state=%s result=%.200s", what, rounds.Load(), current.State, current.Result)
	}
	count := func(where string) int {
		var n int
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM process_receipts WHERE work_id=? AND "+where, work.ID).Scan(&n))
		return n
	}
	for i, command := range commands {
		if i < automatic {
			continue
		}
		var card permissions.Approval
		wait(fmt.Sprintf("approval for step %d", i), func() bool {
			list, e := s.Approvals(ctx, session.ID, "", 10)
			sqltest.Require(t, e)
			if len(list.Pending) != 1 {
				return false
			}
			card = list.Pending[0]
			return true
		})
		if count("1") != i || card.Category != permissions.Exec || card.Summary != command || !slices.Equal(card.AllowedDecisions, []string{"allow_once", "deny"}) {
			t.Fatal("unbound command or premature dispatch", i, len(card.Summary))
		}
		if command == longCommand {
			api := sqltest.NewSecurityHTTP(s, httpserver.Config{})
			raw := sqltest.PCRequest(t, api, "GET", "/api/v1/approvals?sessionId="+session.ID, "", 200)
			var response struct{ Pending []permissions.Approval }
			sqltest.Require(t, json.Unmarshal(raw, &response))
			if !reviewedLong.Load() || len(response.Pending) != 1 || response.Pending[0].Summary != command {
				t.Fatal("reviewer or approval API lost part of the command")
			}
		}
		if command == "touch ./approved && true # review" {
			if _, err := os.Stat(filepath.Join(cfg.AssistantHome, "approved")); !os.IsNotExist(err) {
				t.Fatal("write ran before approval")
			}
		}
		decision := permissions.Decision{SessionID: session.ID, Revision: card.Revision, Decision: permissions.AllowAlways}
		if _, e := s.DecideApproval(ctx, card.ID, decision); e == nil {
			t.Fatal("standing grant accepted")
		}
		decision.Decision = permissions.AllowOnce
		_, err = s.DecideApproval(ctx, card.ID, decision)
		sqltest.Require(t, err)
	}
	// Registration reserves a pending receipt before StartProcess. Revoking in
	// that gap correctly prevents launch, but cannot exercise killing a process.
	wait("running command", func() bool { return observer.started.Load() && count("status='pending'") == 1 })
	inv, err := s.PermissionInventory(ctx, permissions.Exec)
	sqltest.Require(t, err)
	if inv.Entries[0].Mode != permissions.Ask {
		t.Fatal(inv)
	}
	sqltest.Require(t, s.SetExecPermission(ctx, permissions.RuleChange{Revision: inv.Revision, Mode: permissions.Deny}))
	wait("revoked and stopped", func() bool {
		return count("stop_reason='authority_revoked' AND stop_confirmed_at IS NOT NULL AND completion_sha256 IS NOT NULL") == 1
	})
	wait("reply", func() bool { current, _ := s.WorkByID(ctx, session.ID, work.ID); return current.State == "completed" })
	if int(rounds.Load()) != len(commands)+1 || count("status='inline'") != len(commands) || int(reviews.Load()) != 4+strings.Count(strings.Join(initial, ";"), "du -hd 1 ~") {
		t.Fatal("duplicate or missing result", rounds.Load(), reviews.Load())
	}
	if slices.Contains(initial, "touch workspace/notes/auto") {
		_, err = os.Stat(filepath.Join(cfg.AssistantHome, "workspace/notes", "auto"))
		sqltest.Require(t, err)
	}
	_, err = os.Stat(filepath.Join(cfg.AssistantHome, "approved"))
	sqltest.Require(t, err)
	// Later turns can include budget guidance or a summary after the tool result.
	for i, want := range []string{"isolated", "test", `"exitCode":0`, "killed"} {
		var reply string
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT model_reply_json FROM process_receipts WHERE work_id=? AND call_id=?", work.ID, fmt.Sprintf("run%d", automatic+i)).Scan(&reply))
		if !strings.Contains(reply, want) {
			t.Errorf("missing %q in receipt: %.200s", want, reply)
		}
	}
	var modelIDs, cards int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(DISTINCT r.payload_json->>'reviewId'),
		(SELECT count(*) FROM approvals WHERE work_id=?1) FROM process_receipts p
		JOIN work_records r ON r.work_id=p.work_id AND r.domain='exec_review:'||p.step_seq||':'||p.call_id
		WHERE p.work_id=?1 AND lower(r.payload_json->>'callSha256')=p.call_sha256 AND r.payload_json->>'reviewId'<>''`, work.ID).Scan(&modelIDs, &cards))
	if modelIDs != strings.Count(strings.Join(initial, ";"), "du -hd 1 ~") || cards != len(commands)-automatic {
		t.Fatal("model and human receipts", modelIDs, cards)
	}
}
