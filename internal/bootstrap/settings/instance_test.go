package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	releaseinfo "github.com/dearsprout/sprout/internal/bootstrap/release"
	"github.com/dearsprout/sprout/internal/bootstrap/service"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	tools "github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/bootstrap/update"
	setuptools "github.com/dearsprout/sprout/internal/features/setup/tools"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

func TestInstanceConfigWhitelistAndRevision(t *testing.T) {
	raw := providersFixture + "settings: {connectors_token: redacted-test-token}\n"
	live, _, path := testModelSettings(t, raw)
	impl := Instance{LiveModels: live}
	settings, err := impl.Settings(t.Context(), "settings")
	sqltest.Require(t, err)
	providers, err := impl.Settings(t.Context(), "model_providers")
	sqltest.Require(t, err)
	body, _ := json.Marshal(settings)
	if strings.Contains(string(body), "file-key") || strings.Contains(string(body), "example.org") || strings.Contains(string(body), "redacted-test-token") || !*settings.Items["settings.connectors_token"].Configured || !*providers.Items["model_providers.p1.api_key"].Configured {
		t.Fatal("unexpected configured state", string(body))
	}
	for _, field := range []string{"level", "permissions.level", "security.approval.level", "security.approval", "roles.browser.timeout", "settings.connectors_token", "roles.main.api_key", "private/x"} {
		if _, err := impl.SetSetting(t.Context(), settings.Revision, field, json.RawMessage(`"2m"`)); err == nil {
			t.Fatal("accepted", field)
		}
	}
	after, err := impl.SetSetting(t.Context(), settings.Revision, "roles.main.timeout", json.RawMessage(`"90s"`))
	sqltest.Require(t, err)
	if after.Revision == settings.Revision || after.Value != "90s" {
		t.Fatal("update not live")
	}
	if _, err := impl.SetSetting(t.Context(), settings.Revision, "roles.summary.timeout", json.RawMessage(`"44s"`)); err == nil {
		t.Fatal("stale writer")
	}
	current, err := os.ReadFile(path)
	sqltest.Require(t, err)
	if !strings.Contains(string(current), "timeout: 30s") || !strings.Contains(string(current), "redacted-test-token") || !strings.Contains(string(current), "file-key") {
		t.Fatal("unrelated config changed")
	}
}

func TestInstanceRestartRecovery(t *testing.T) {
	t.Run("restart", func(t *testing.T) { testInstanceResume(t, "sprout.restart", `"restarted":true`, true) })
	t.Run("upgrade", func(t *testing.T) { testInstanceResume(t, "sprout.apply_update", `"success":true`, true) })
	t.Run("rollback", func(t *testing.T) { testInstanceResume(t, "sprout.apply_update", `"success":false`, false) })
}
func testInstanceResume(t *testing.T, action, want string, success bool) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	previous := releaseinfo.BuildVersion
	releaseinfo.BuildVersion = "0.1.0"
	defer func() { releaseinfo.BuildVersion = previous }()
	t.Setenv("SPROUT_RELEASE_URL", "https://example.invalid")

	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	var requests, launches atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string }
			Tools    []struct{ Function llm.Tool }
		}
		if err := sqltest.DecodeModelFixture(r.Body, &req); err != nil || len(req.Messages) == 0 {
			t.Error("invalid model request", err)
			http.Error(out, "invalid", 400)
			return
		}
		out.Header().Set("Content-Type", "application/json")
		switch requests.Add(1) {
		case 1:
			var names []string
			for _, item := range req.Tools {
				names = append(names, item.Function.Name)
			}
			sqltest.WriteNamespaceLoad(t, out, names, "load", "sprout")
		case 2:
			sqltest.WriteToolCall(out, "restart", action, "{}")
		case 3:
			last := req.Messages[len(req.Messages)-1]
			if last.Role != "tool" || !strings.Contains(last.Content, want) {
				t.Errorf("missing recovered receipt: %s", last.Content)
			}
			fmt.Fprint(out, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"重启完成。"}}]}`)
		default:
			t.Error("unexpected repeat")
			http.Error(out, "extra request", 400)
		}
	}))
	defer fixture.Close()
	launch := make(chan struct{}, 1)
	serviceUpdates := &update.Service{Store: s}
	serviceUpdates.Config.Home = home
	var operation string
	if action == "sprout.apply_update" {
		now := time.Now()
		state := update.Record{Source: update.ReleaseBase("")}
		state.State = "available"
		state.LastCheckedAt = &now
		state.LatestVersion = "0.2.0"
		state.Release = update.Manifest{Version: state.LatestVersion, Schema: releaseinfo.BuildInfo().Schema, ConfigVersion: 1, Platforms: map[string]update.Asset{runtime.GOOS + "-" + runtime.GOARCH: {File: "sprout", Size: 1, SHA256: strings.Repeat("a", 64)}}}
		sqltest.Require(t, state.Save(home))
		serviceUpdates.Launch = func(_ context.Context, id string) error {
			operation = id
			go func() {
				state := update.Read(home)
				state.State = "waiting"
				if err := state.Save(home); err != nil {
					t.Error(err)
					return
				}
				control := &update.Control{}
				control.Current.Store(serviceUpdates)
				for ctx.Err() == nil {
					out := httptest.NewRecorder()
					control.Reserve(out, httptest.NewRequest("POST", "/update/idle?id="+id, nil))
					if out.Code != 200 {
						t.Error(out.Code)
						return
					}
					if strings.TrimSpace(out.Body.String()) == "true" {
						launches.Add(1)
						launch <- struct{}{}
						return
					}
					time.Sleep(50 * time.Millisecond)
				}
			}()
			return nil
		}
	}

	start := func(boot string) (context.CancelFunc, chan struct{}) {
		child, cancel := context.WithCancel(ctx)
		service := Instance{Service: serviceUpdates, Restarter: service.Restarter{Store: s, Boot: boot, Launch: func() (<-chan error, error) {
			launches.Add(1)
			launch <- struct{}{}
			return make(chan error), nil
		}}}
		runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: fixture.URL, Model: "fixture"}, nil, nil, nil, nil, tools.WithInstance(service))
		done := make(chan struct{})
		go func() { defer close(done); _ = runtime.Run(child) }()
		return cancel, done
	}
	run, err := s.Submit(ctx, w.Submission{SessionID: session.ID, Text: "重启服务，我同意了"})
	sqltest.Require(t, err)
	cancel, done := start("first")
	defer cancel()
	var card p.Approval
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		page, err := s.Approvals(ctx, session.ID, "", 5)
		sqltest.Require(t, err)
		if len(page.Pending) > 0 {
			card = page.Pending[0]
			break
		}
	}
	if card.ID == "" || card.Category != p.Instance || card.Action != action || card.Explanation == "" || launches.Load() != 0 {
		t.Fatal("manual card required", card)
	}
	if _, err = s.DecideApproval(ctx, card.ID, p.Decision{SessionID: session.ID, Revision: card.Revision, Decision: p.AllowAlways}); err == nil {
		t.Fatal("standing grant accepted")
	}
	_, err = s.Pool.ExecContext(ctx, `INSERT INTO voice_transcripts(call_id,session_id,context_json) VALUES('call',?,'{}')`, session.ID)
	sqltest.Require(t, err)
	_, err = s.DecideApproval(ctx, card.ID, p.Decision{SessionID: session.ID, Revision: card.Revision, Decision: p.AllowOnce})
	sqltest.Require(t, err)
	select {
	case <-launch:
		t.Fatal("restarted with call in progress")
	case <-time.After(400 * time.Millisecond):
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE voice_transcripts SET has_ended=1`)
	sqltest.Require(t, err)
	select {
	case <-launch:
	case <-time.After(8 * time.Second):
		t.Fatal("restart never armed")
	}
	cancel()
	<-done
	// The second session represents a new process with a fresh claim gate.
	s.Restarting.Store(false)
	if action == "sprout.apply_update" {
		sqltest.Require(t, s.RecordUpdateResult(ctx, operation, map[string]any{"id": operation, "success": success}))
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=utc_now() WHERE work_id=?`, run.ID)
	sqltest.Require(t, err)
	cancel2, done2 := start("second")
	defer func() { cancel2(); <-done2 }()
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		result, err := s.WorkByID(ctx, session.ID, run.ID)
		sqltest.Require(t, err)
		if result.State == "completed" {
			if result.Result != "重启完成。" || requests.Load() != 3 || launches.Load() != 1 {
				t.Fatal("restart did not resume once", result.Result, requests.Load(), launches.Load())
			}
			return
		}
		if result.State == "failed" {
			t.Fatal(result.Error)
		}
	}
	t.Fatal("restart recovery timed out")
}

func TestConfigSetRequiresMatchingCard(t *testing.T) {
	s, ctx := sqltest.Database(t)
	live, _, _ := testModelSettings(t, providersFixture)
	instance := Instance{LiveModels: live, Restarter: service.Restarter{Store: s}}
	reg := tools.New(s, nil, nil, nil, nil, nil, tools.WithInstance(instance))
	read := func() setuptools.Settings {
		v, e := instance.Settings(ctx, "roles")
		sqltest.Require(t, e)
		return v
	}
	rev := read().Revision
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	run, err := s.Submit(ctx, w.Submission{SessionID: session.ID, Text: "改时限"})
	sqltest.Require(t, err)
	run, err = s.Claim(ctx, "owner", time.Minute)
	sqltest.Require(t, err)
	get := tool.Call{ToolCall: llm.ToolCall{ID: "get", Name: "sprout.get_config", Arguments: `{"section":"roles"}`}, Step: 1}
	var snapshot setuptools.Settings
	if json.Unmarshal([]byte(sqltest.Invoke(reg, ctx, run, get)), &snapshot) != nil || snapshot.Revision != rev || !snapshot.Items["roles.main.timeout"].Editable {
		t.Fatal("invalid tool response")
	}
	for field, value := range map[string]string{"search.hn.enabled": "false", "search.hn.weight": "2.25", "roles.main.timeout": "null", "local_speech.vocabulary": `["样例"]`} {
		typedCall := tool.Call{ToolCall: llm.ToolCall{ID: "preview", Name: "sprout.set_config", Arguments: fmt.Sprintf(`{"field":%q,"value":%s,"revision":%d}`, field, value, rev)}, Step: 1}
		action, required, e := reg.ApprovalFor(ctx, run, 1, typedCall)
		if e != nil || !required || !action.ScreenOnly || !strings.Contains(action.Summary, "从") || !strings.Contains(action.Summary, "改为") {
			t.Fatal("typed UI approval", field, e)
		}
	}
	call := tool.Call{ToolCall: llm.ToolCall{ID: "set", Name: "sprout.set_config", Arguments: fmt.Sprintf(`{"field":"roles.main.timeout","value":"100s","revision":%d}`, rev)}, Step: 1}
	act, needs, err := reg.ApprovalFor(ctx, run, 1, call)
	sqltest.Require(t, err)
	if !needs || !act.ScreenOnly || act.Category != p.Instance {
		t.Fatal("no UI check", act)
	}
	act.Arguments = call.Arguments
	act.ModelReviewID = "untrusted"
	act.AutoApproved = true
	sqltest.InvokeAuthorized(reg, ctx, run, call, act)
	if read().Revision != rev {
		t.Fatal("model approved a change")
	}
	act.ModelReviewID = ""
	act.AutoApproved = false
	gate := approval.NewDispatcher(s)
	cp := agent.Checkpoint{Version: 1, PendingStep: call.Step, Pending: []llm.ToolCall{call.ToolCall}, InFlight: &agent.InFlightCall{ID: call.ID}}
	auth, err := gate.PrepareDispatch(ctx, run, act, cp)
	sqltest.Require(t, err)
	if auth.Result != p.AskUser {
		t.Fatal("expected card", auth)
	}
	page, err := s.ActiveApprovals(ctx, run.SessionID)
	sqltest.Require(t, err)
	if len(page.Pending) != 1 || !strings.Contains(page.Pending[0].Summary, "100s") || !strings.Contains(page.Pending[0].Summary, "主聊岗位时限") {
		t.Fatal("missing config diff", page)
	}
	card := page.Pending[0]
	_, err = s.DecideApproval(ctx, card.ID, p.Decision{SessionID: run.SessionID, Revision: card.Revision, Decision: p.AllowOnce})
	sqltest.Require(t, err)
	run, err = s.Claim(ctx, "next", time.Minute)
	sqltest.Require(t, err)
	auth, err = gate.PrepareDispatch(ctx, run, act, cp)
	sqltest.Require(t, err)
	if auth.Result != p.Allow || auth.Approval == nil {
		t.Fatal("missing receipt", auth)
	}
	act.Approval = auth.Approval
	tampered := call
	tampered.Arguments = strings.Replace(call.Arguments, "100s", "200s", 1)
	sqltest.InvokeAuthorized(reg, ctx, run, tampered, act)
	if read().Revision != rev {
		t.Fatal("changed target used prior decision")
	}
	result := sqltest.InvokeAuthorized(reg, ctx, run, call, act)
	if read().Items["roles.main.timeout"].Value != "100s" {
		t.Fatal("confirmed update was not saved", result.Content)
	}
	for _, key := range []string{"level", "permissions.level", "security.approval.level", "security.approval", "roles.main.api_key", "settings.connectors_token"} {
		c := call
		c.Arguments = strings.Replace(c.Arguments, "roles.main.timeout", key, 1)
		if _, _, err := reg.ApprovalFor(ctx, run, c.Step, c); err == nil || !strings.Contains(err.Error(), "设置页") {
			t.Fatal("invalid field accepted", key, err)
		}
	}
}
