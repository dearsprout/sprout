package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	hostexec "github.com/dearsprout/sprout/internal/adapters/exec/host"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/bootstrap/roles"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/features/assistant"
	"github.com/dearsprout/sprout/internal/features/voice"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/builtin"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	security "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

// Both models are scripted. Admission, approval HTTP/SSE, the restarted worker,
// and the supervised command in a disposable workspace use production code.
func TestVoiceExecApproval(t *testing.T) {
	supervisor := filepath.Join(t.TempDir(), "supervisor")
	if b, err := exec.Command("go", "build", "-o", supervisor, "../../cmd/sprout").CombinedOutput(); err != nil {
		t.Fatal(err, string(b))
	}
	t.Run("automatic", func(t *testing.T) { testVoiceExec(t, supervisor, "active", "automatic") })
	t.Run("spoken", func(t *testing.T) { testVoiceExec(t, supervisor, "active", "spoken") })
	for _, media := range []string{"active", "hangup", "timeout"} {
		for _, decision := range []string{p.AllowOnce, p.Deny, "expire", "cancel"} {
			if media == "timeout" && decision != p.AllowOnce {
				continue
			}
			t.Run(media+"/"+decision, func(t *testing.T) {
				testVoiceExec(t, supervisor, media, decision)
			})
		}
	}
}

func testVoiceExec(t *testing.T, supervisor, media, decision string) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	call := contract.Session{SessionID: session.ID, CallID: "call"}
	s.VoiceActive = func(room, id string) bool { return room == call.SessionID && id == call.CallID }
	file := "workspace/checked.secret-note"
	if decision == "automatic" {
		file = "workspace/checked"
	}
	sqltest.Require(t, s.BeginVoiceTranscript(ctx, call, contract.Context{}))
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, call, contract.Event{Type: "user.final", ItemID: "turn", Text: "创建空文件 " + file}))
	root, err := filepath.EvalSymlinks(t.TempDir())
	sqltest.Require(t, err)
	cfg := hostexec.Config{Instance: filepath.Join(root, "instance"), UserHome: root, AssistantHome: filepath.Join(root, "shared", "assistant"), StateDir: filepath.Join(root, "instance", "state"), Supervisor: supervisor}
	service, _, closeHost, err := startProcessHost(ctx, s, cfg)
	sqltest.Require(t, err)
	defer closeHost()
	var reviews atomic.Int32
	policy := security.DefaultSecurityConfig().Approval
	policy.Model.Enabled = true
	policy.Voice.Enabled = decision == "spoken"
	var voiceCalls atomic.Int32
	dispatch := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{Voice: func(_ context.Context, in p.UserReview) (p.Result, error) {
		voiceCalls.Add(1)
		if in.Question == "" {
			return p.AskUser, nil
		}
		if in.Question != "现在创建吗" || len(in.Conversation) != 3 || in.Conversation[2].Text != "那就建呗" {
			return p.Deny, nil
		}
		return p.Allow, nil
	}, User: func(context.Context, p.UserReview) (p.Result, error) {
		reviews.Add(1)
		return p.AskUser, nil
	}}, policy)
	model := &llmtest.Script{Replies: []llmtest.Reply{
		{Response: llm.Response{Message: llm.Assistant("intermediate", llm.ToolCall{ID: "cmd", Name: "process.exec", Arguments: `{"command":"touch ` + file + `"}`})}},
		{Response: llm.Response{Message: llm.Assistant("finished")}},
	}}
	worker := func() func() {
		runner := builtin.NewRunner(builtin.Deps{LLM: model, Log: s, Inbox: sqlite.RunInbox{Store: s}, Tools: tool.NewExecutor(tool.NewRegistry(), sqlite.Receipts{Store: s})})
		r := assistant.New(roles.Entry(runner), s, roles.Blueprints(), roles.Key, s, nil, nil, tools.New(s, nil, nil, nil, nil, nil, tools.WithProcessControls(service)), dispatch)
		r.SetAgents(func() assistant.Registry {
			return assistant.Registry{"chat": {Agent: agent.Agent{ID: "chat", Model: agent.Model{Ref: "main"}, Tools: []string{"*"}, Budget: agent.Budget{MaxSteps: 8}}}}
		})
		run, stop := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- r.Run(run) }()
		return sync.OnceFunc(func() { stop(); sqltest.Require(t, <-done) })
	}
	wait := func(what string, ready func() bool) {
		t.Helper()
		for until := time.Now().Add(6 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
			if ready() {
				return
			}
		}
		t.Fatal("missing", what)
	}
	api := sqltest.NewSecurityHTTP(s, server.Config{})
	approvals := func() p.ApprovalList {
		var list p.ApprovalList
		sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, api, "GET", "/api/v1/approvals?sessionId="+session.ID, "", http.StatusOK), &list))
		return list
	}
	var callCtx context.Context
	var hangup context.CancelFunc
	if media == "timeout" {
		callCtx, hangup = context.WithTimeout(ctx, 1500*time.Millisecond)
	} else {
		callCtx, hangup = context.WithCancel(ctx)
	}
	defer hangup()
	type response struct {
		result contract.TaskResult
		err    error
	}
	reply := make(chan response, 1)
	notices := make(chan contract.PendingApproval, 2)
	go func() {
		result, err := (&voice.Service{Store: s}).Execute(callCtx, call, contract.ToolCall{ID: "handoff", Name: "voice.delegate", UserItemID: "turn", Arguments: `{"task":"创建 ` + file + `"}`, Notify: func(_ context.Context, card contract.PendingApproval) { notices <- card }})
		reply <- response{result, err}
	}()
	stop := worker()
	defer stop()
	if decision == "automatic" {
		select {
		case out := <-reply:
			if out.err != nil || out.result.Status != "completed" || reviews.Load() != 0 || len(approvals().Pending) > 0 || len(notices) > 0 {
				t.Fatal(out)
			}
			if _, err := os.Stat(filepath.Join(cfg.AssistantHome, file)); err != nil {
				t.Fatal(err)
			}
		case <-time.After(6 * time.Second):
			t.Fatal("ordinary command did not complete")
		}
		return
	}
	if decision == "spoken" {
		select {
		case n := <-notices:
			if !n.Oral || !strings.Contains(n.Question, file) || len(approvals().Pending) != 0 {
				t.Fatal(n)
			}
			sqltest.Require(t, s.ApplyVoiceTranscript(ctx, call, contract.Event{Type: "assistant.final", ResponseID: "q", Text: "现在创建吗"}))
			sqltest.Require(t, s.ApplyVoiceTranscript(ctx, call, contract.Event{Type: "user.final", ItemID: "answer", Text: "那就建呗"}))
			sqltest.Require(t, s.RecordVoiceAnswer(ctx, call, n, contract.VoiceAnswer{ItemID: "answer", ResponseID: "q"}))
		case <-time.After(4 * time.Second):
			t.Fatal("no spoken question")
		}
		select {
		case out := <-reply:
			if out.err != nil || out.result.Status != "completed" || voiceCalls.Load() != 2 || len(approvals().Recent) != 0 || len(approvals().Pending) != 0 {
				t.Fatal(out, voiceCalls.Load())
			}
			if _, err := os.Stat(filepath.Join(cfg.AssistantHome, file)); err != nil {
				t.Fatal(err)
			}
		case <-time.After(6 * time.Second):
			t.Fatal("no resumed command")
		}
		return
	}
	wait("approval card", func() bool { return len(approvals().Pending) == 1 })
	stop()
	card := approvals().Pending[0]
	if card.Category != p.Exec || card.Summary != "touch "+file || card.SessionID != session.ID || !slices.Equal(card.AllowedDecisions, []string{p.AllowOnce, p.Deny}) {
		t.Fatal(card)
	}
	if media != "active" {
		want := context.Canceled
		if media == "hangup" {
			hangup()
		} else {
			want = context.DeadlineExceeded
		}
		select {
		case out := <-reply:
			if !errors.Is(out.err, want) {
				t.Fatal(out)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("media wait did not end")
		}
		sqltest.Require(t, s.EndVoiceTranscript(ctx, call))
		if pending := approvals().Pending; len(pending) != 1 || pending[0].ID != card.ID || pending[0].Revision != card.Revision || !pending[0].ExpiresAt.Equal(card.ExpiresAt) {
			t.Fatal("media end changed approval", pending)
		}
	}
	checkFile := func(want bool) {
		t.Helper()
		_, err := os.Stat(filepath.Join(cfg.AssistantHome, file))
		if (want && err != nil) || (!want && !os.IsNotExist(err)) {
			t.Fatal("wrong command side effect", err)
		}
	}
	checkFile(false)
	parked, err := s.WorkByID(ctx, session.ID, card.WorkID)
	sqltest.Require(t, err)
	if parked.WaitingApprovalID != card.ID || parked.VoiceCallID != call.CallID || parked.Resume == nil || len(parked.Resume.Cursor.Pending) != 1 || parked.Resume.Cursor.Pending[0].ID != "cmd" {
		t.Fatal("lost pending call")
	}
	decide := func(choice string, status int) {
		body := fmt.Sprintf(`{"sessionId":%q,"revision":%d,"decision":%q}`, session.ID, card.Revision, choice)
		sqltest.PCRequest(t, api, "POST", "/api/v1/approvals/"+card.ID+"/decision", body, status)
	}
	states := []p.ApprovalStatus{p.Pending}
	switch decision {
	case "expire":
		past := common.TimeBind(time.Now().Add(-time.Second))
		_, err = s.Pool.ExecContext(ctx, "UPDATE approvals SET expires_at=? WHERE approval_id=?", past, card.ID)
		sqltest.Require(t, err)
		_, err = s.Pool.ExecContext(ctx, "UPDATE work_executions SET approval_expires_at=? WHERE approval_id=?", past, card.ID)
		sqltest.Require(t, err)
		decide(p.AllowOnce, http.StatusConflict)
		states = append(states, p.Expired)
	case "cancel":
		sqltest.Require(t, s.CancelWork(ctx, card.WorkID))
		decide(p.AllowOnce, http.StatusConflict)
		states = append(states, p.Revoked)
	case p.Deny:
		decide(p.Deny, http.StatusOK)
		states = append(states, p.Denied)
	case p.AllowOnce:
		decide(p.AllowOnce, http.StatusOK)
		decide(p.AllowOnce, http.StatusOK)
		states = append(states, p.Approved, p.Consumed)
	}
	stopAgain := worker()
	defer stopAgain()
	wantStatus := "completed"
	if decision == "cancel" {
		wantStatus = "cancelled"
	}
	wait(wantStatus, func() bool {
		result, err := s.VoiceTaskResult(ctx, call, card.WorkID)
		sqltest.Require(t, err)
		return result.Status == wantStatus
	})
	stopAgain()
	if media == "active" {
		select {
		case out := <-reply:
			if out.err != nil || out.result.Status != wantStatus || out.result.WorkID != card.WorkID || decision != "cancel" && (!out.result.PublishedToChat || out.result.Text != "finished") {
				t.Fatal(out)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("missing call result")
		}
	}
	checkFile(decision == p.AllowOnce)
	var receipts int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM process_receipts WHERE work_id=?", card.WorkID).Scan(&receipts))
	if decision == p.AllowOnce && receipts != 1 || decision != p.AllowOnce && receipts != 0 {
		t.Fatal("unexpected command dispatch count", receipts)
	}
	list := approvals()
	if reviews.Load() != 0 || len(list.Pending) != 0 || len(list.Recent) != 1 || list.Recent[0].Status != states[len(states)-1] {
		t.Fatal("review repeated or decision lost", reviews.Load(), list)
	}
	events, err := s.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	var got []p.ApprovalStatus
	for _, event := range events {
		if event.Type == "approval.updated" {
			var update p.Approval
			sqltest.Require(t, json.Unmarshal(event.Data, &update))
			if update.ID != card.ID {
				t.Fatal("unrelated approval event")
			}
			got = append(got, update.Status)
		}
	}
	if !slices.Equal(got, states) {
		t.Fatalf("approval events %v want %v", got, states)
	}
	if decision == "cancel" {
		if len(model.Requests) != 1 {
			t.Fatal("cancelled call resumed")
		}
		return
	}
	if len(model.Requests) != 2 || model.Requests[1].Model != "main" {
		t.Fatal("unexpected inference on resume", len(model.Requests))
	}
	expected := map[string]string{p.AllowOnce: `"exitCode":0`, p.Deny: "not approved", "expire": "expired"}[decision]
	if !slices.ContainsFunc(model.Requests[1].Messages, func(msg llm.Message) bool { return msg.CallID() == "cmd" && strings.Contains(msg.Text(), expected) }) {
		t.Fatal("wrong command receipt on resume", expected)
	}
	messages, err := s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	last := 1
	if len(messages) != last+1 || messages[0].Voice == nil || messages[last].Text != "finished" || messages[last].Voice != nil {
		t.Fatal("unexpected chat projection", messages)
	}
}
