package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/agent/toolserver"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	"github.com/dearsprout/sprout/internal/bootstrap/roles"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/dearsprout/sprout/internal/capabilities/skill"
	alarms "github.com/dearsprout/sprout/internal/features/alarms/contract"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/identity"
	models "github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	role "github.com/dearsprout/sprout/internal/features/roles"
	roledata "github.com/dearsprout/sprout/internal/features/roles/contract"
	setup "github.com/dearsprout/sprout/internal/features/setup/contract"
	setuptools "github.com/dearsprout/sprout/internal/features/setup/tools"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	security "github.com/dearsprout/sprout/internal/security/review"
	permission "github.com/dearsprout/sprout/internal/security/review/permission"
)

type installFixture struct {
	models.Source
	browser, program setup.Item
	speech           data.LocalSpeech
	starts           int
}

func (f *installFixture) Current() models.Configuration {
	return models.Configuration{
		ReadLocal: func() data.LocalSpeech { return f.speech },
		Snapshot:  models.Snapshot{Revision: 1, Roles: []models.RoleStatus{{ID: data.Speech, Editable: true}}, Providers: []models.Provider{{ID: data.LocalProvider, Available: true, Roles: []data.Role{data.Speech}, Models: []models.Candidate{{ID: data.LocalModel}}}}},
	}
}
func (f *installFixture) Save(context.Context, data.Role, string, string, int64) (models.Configuration, error) {
	f.speech.Selected = true
	if f.speech.State == data.NotDownloaded {
		f.starts++
		f.speech.State = data.Verifying
	}
	return f.Current(), nil
}
func (f *installFixture) BrowserItem() setup.Item { return f.browser }
func (f *installFixture) InstallBrowser(context.Context) setup.Item {
	f.starts++
	f.browser.State = "installing"
	return f.browser
}
func (f *installFixture) List(context.Context) ([]cc.Entry, error) { panic("unexpected login probe") }
func (f *installFixture) Programs() []setup.Program {
	return []setup.Program{{Connector: "sample", Install: &f.program}}
}
func (f *installFixture) Install(context.Context, string, func()) (cc.Entry, bool, error) {
	f.starts++
	f.program.State = "installing"
	return cc.Entry{}, true, nil
}

func TestSetupInstallationWait(t *testing.T) {
	for _, mode := range []string{"installed", "already installed", "failed", "interrupted", "early failure", "expired", "new input", "cancel queued", "connector", "local ready", "local failed", "local already ready", "mcp"} {
		t.Run(mode, func(t *testing.T) {
			db, ctx := sqltest.Database(t)
			session, err := db.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			if mode == "connector" {
				session, err = db.CreateSession(ctx, chat.SessionInput{Kind: chat.SessionSideChat, Title: "安装"})
				sqltest.Require(t, err)
			}
			const phone = "a0b1c2d3-e4f5-4678-9012-abcdef123456"
			_, err = db.RegisterIOSInstallation(ctx, phone, [32]byte{}, alarms.Authorized)
			sqltest.Require(t, err)
			submit := func(text string) {
				_, err := db.Submit(ctx, w.Submission{Kind: "chat", SessionID: session.ID, Text: text, DeviceBinding: w.DeviceBinding{InstallationID: phone}})
				sqltest.Require(t, err)
			}
			submit("准备好后继续")
			work, err := db.Claim(ctx, "setup", time.Minute)
			sqltest.Require(t, err)
			f := &installFixture{browser: setup.Item{ID: "browser", Supported: true, State: "missing"}, program: setup.Item{ID: "connector:sample", Supported: true, State: "missing"}, speech: data.LocalSpeech{Supported: true, State: data.NotDownloaded}}
			svc := &setuptools.Service{Store: db, Models: models.New(f, nil, nil, nil), Programs: f, Browser: f}
			registry := tools.New(db, nil, nil, nil, nil, nil, tools.WithSetup(svc))
			name, args, id := "setup.install", `{"item":"browser"}`, "browser"
			switch mode {
			case "connector":
				args, id = `{"item":"connector:sample"}`, f.program.ID
			case "already installed":
				f.browser.State = "installed"
			case "local ready", "local failed", "local already ready":
				name, id = "setup.set_model", data.LocalProvider
				args = fmt.Sprintf(`{"roles":["speech"],"provider":%q,"model":%q,"revision":1}`, id, data.LocalModel)
				if mode == "local already ready" {
					f.speech.State = data.Ready
				}
			}
			if mode == "mcp" {
				runInstallMCP(t, db, registry, work)
			} else {
				for step := 1; step <= 2; step++ {
					c := tool.Call{ToolCall: llm.ToolCall{Name: name, ID: "install", Arguments: args}, Step: step}
					action, ok, err := registry.ApprovalFor(ctx, work, step, c)
					if err != nil || !ok {
						t.Fatal(action, ok, err)
					}
					action.Arguments, action.FullApproved = args, true
					out := sqltest.InvokeAuthorized(registry, ctx, work, c, action)
					if strings.Contains(mode, "already") {
						pending, err := db.PendingInstalls(ctx)
						state := "installed"
						if id == data.LocalProvider {
							state = data.Ready
						}
						if err != nil || len(pending) != 0 || f.starts != 0 || !strings.Contains(out.Content, fmt.Sprintf(`"state":%q`, state)) {
							t.Fatal(err, pending, out)
						}
						return
					}
					if !strings.Contains(out.Content, `"auto_resume":true`) || id == data.LocalProvider && !strings.Contains(out.Content, "已开始下载，就绪后自动启用") {
						t.Fatal(out)
					}
					if id == data.LocalProvider {
						name, args = "setup.install", fmt.Sprintf(`{"item":%q}`, id)
					}
				}
			}
			if f.starts != 1 {
				t.Fatal("unexpected install count", f.starts)
			}
			pending, err := db.PendingInstalls(ctx)
			sqltest.Require(t, err)
			if len(pending) != 1 || pending[0].WorkID != work.ID || pending[0].ItemID != id {
				t.Fatal(pending)
			}
			cards, err := db.WaitingConnectors(ctx)
			if err != nil || len(cards) != 0 {
				t.Fatal(err, cards)
			}
			sqltest.Require(t, svc.ResumeInstalls(ctx))
			want := setup.InstallResult{Item: id, State: "installed"}
			if mode == "early failure" {
				f.browser.State, f.browser.Reason = "failed", "启动失败"
				want.State, want.Reason = f.browser.State, f.browser.Reason
				sqltest.Require(t, svc.ResumeInstalls(ctx))
				f.browser.State, f.browser.Reason = "installed", ""
			}
			sqltest.Require(t, db.Finish(ctx, work, "正在准备。", ""))
			history, err := db.Messages(ctx, session.ID, 10)
			if err != nil || len(history) != 2 || len(history[1].Cards) != 0 {
				t.Fatal(history, err)
			}
			switch mode {
			case "failed":
				f.browser.State, f.browser.Reason = "failed", "校验失败"
				want.State, want.Reason = f.browser.State, f.browser.Reason
			case "interrupted":
				f.browser.State = "detected"
				want.State, want.Reason = "failed", "安装未完成，当前没有正在运行的安装任务。"
			case "local failed":
				f.speech.State, f.speech.Reason = data.Failed, "磁盘空间不足"
				want.State, want.Reason = f.speech.State, f.speech.Reason
			case "local ready":
				f.speech.State = data.Preparing
				sqltest.Require(t, svc.ResumeInstalls(ctx))
				f.speech.State, want.State = data.Ready, data.Ready
			case "connector":
				f.program.State = "installed"
			default:
				f.browser.State = "installed"
			}
			switch mode {
			case "early failure", "interrupted", "local ready":
				db.Close()
				db, err = sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
				sqltest.Require(t, err)
				defer db.Close()
				svc.Store = db
			case "expired":
				_, err = db.Pool.ExecContext(ctx, "UPDATE connector_waits SET expires_at=utc_now()")
				sqltest.Require(t, err)
			case "new input":
				submit("换个话题")
			}
			var wg sync.WaitGroup
			for range 3 {
				wg.Go(func() {
					if err := svc.ResumeInstalls(ctx); err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			var count int
			sqltest.Require(t, db.Pool.QueryRowContext(ctx, "SELECT count(*) FROM work_items WHERE parent_work_id=?", work.ID).Scan(&count))
			if mode == "expired" || mode == "new input" {
				if count != 0 {
					t.Fatal(count)
				}
				return
			}
			if count != 1 {
				t.Fatal(count)
			}
			if mode == "cancel queued" {
				submit("新的任务")
			}
			next, err := db.Claim(ctx, "resume", time.Minute)
			sqltest.Require(t, err)
			if mode == "cancel queued" {
				if next.ParentID != "" || next.Text != "新的任务" || len(next.PendingInstalls) != 1 || next.PendingInstalls[0].Result != want {
					t.Fatal(next.Submission)
				}
				return
			}
			fact, _ := json.Marshal(want)
			if next.ParentID != work.ID || next.Text != work.Text || next.ConnectorContinuation != setup.InstallWaitPrefix+string(fact) || !next.SetupText() || next.InstallationID != phone || next.UserRequest() != work.Text || next.ApprovalSubject().WorkID != next.ID {
				t.Fatal(next.Submission)
			}
			history, err = db.Messages(ctx, session.ID, 10)
			if err != nil || len(history) != 2 {
				t.Fatal(err, history)
			}
			if mode == "connector" || mode == "installed" {
				checkInstallApproval(t, db, registry, next)
			}
			if mode == "mcp" || mode == "failed" {
				checkInstallContext(t, db, registry, next, string(fact), mode == "mcp")
			}
		})
	}
}

func checkInstallContext(t *testing.T, db *sqlite.Store, registry *tools.Registry, work w.Work, fact string, persistent bool) {
	ctx := t.Context()
	r := &roledata.Role{Work: work, Store: db, Log: db, Registry: registry, Skills: &skill.Catalog{}, Allowed: func(context.Context, tool.Call) bool { return true }, Agent: agent.Agent{ID: "chat", Model: agent.Model{Ref: "test"}, Tools: []string{"*"}}}
	if persistent {
		r.Agent.Model.Runtime = "fixture"
	}
	role.Bind(r, identity.NewDocuments(t.TempDir()))
	sqltest.Require(t, roles.Blueprints()["chat"](ctx, r))
	system, dynamic, err := agent.Render(ctx, r.Agent.Prompts, prompt.RenderInput{}, r.Agent.Dynamic)
	sqltest.Require(t, err)
	wantDynamic := persistent || len(work.PendingInstalls) > 0
	if strings.Contains(system, fact) == wantDynamic || strings.Count(strings.Join(dynamic, "\n")+system, fact) != 1 {
		t.Fatal("missing or misplaced installation fact")
	}
}

// The fake driver uses the loopback server and the ordinary tool pipeline.
type installDriver struct {
	external.Thread
	endpoint external.Endpoint
	t        *testing.T
	wg       sync.WaitGroup
}

func (s *installDriver) Open(_ context.Context, spec external.ThreadSpec) (external.Thread, error) {
	s.endpoint = spec.Tools
	return s, nil
}
func (*installDriver) ID() string                   { return "fixture" }
func (s *installDriver) Close() error               { s.wg.Wait(); return nil }
func (*installDriver) Cancel(context.Context) error { return nil }
func (s *installDriver) Prompt(ctx context.Context, _ external.Input) (<-chan external.Event, error) {
	events := make(chan external.Event, 2)
	s.wg.Go(func() {
		defer close(events)
		for range 2 {
			req, err := http.NewRequestWithContext(ctx, "POST", s.endpoint.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"setup__install","arguments":{"item":"browser"}}}`))
			if err != nil {
				s.t.Error(err)
				return
			}
			req.Header.Set("Authorization", "Bearer "+s.endpoint.Token)
			req.Header.Set("Content-Type", "application/json")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				s.t.Error(err)
				return
			}
			var reply struct {
				Result struct{ Content []struct{ Text string } }
			}
			err = json.NewDecoder(res.Body).Decode(&reply)
			res.Body.Close()
			if err != nil || len(reply.Result.Content) != 1 || !strings.Contains(reply.Result.Content[0].Text, "auto_resume") {
				s.t.Error("MCP install failed", reply, err)
				return
			}
		}
		events <- external.Event{Kind: external.MessageDone, Text: "正在准备。"}
		events <- external.Event{Kind: external.TurnDone}
	})
	return events, nil
}
func (*installDriver) PrepareDispatch(_ context.Context, _ w.Work, a permission.Action, _ agent.Checkpoint) (permission.Authorization, error) {
	if !a.Setup() || a.Name != "setup.install" {
		return permission.Authorization{}, fmt.Errorf("unexpected action %s", a.Name)
	}
	return permission.Authorization{Result: permission.Allow, FullApproved: true}, nil
}
func runInstallMCP(t *testing.T, db *sqlite.Store, registry *tools.Registry, work w.Work) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	d := &installDriver{t: t}
	r := &roledata.Role{Work: work, Store: db, Registry: registry, Skills: &skill.Catalog{}, Lease: time.Minute, Authorizer: d, Allowed: func(_ context.Context, c tool.Call) bool { return c.Name == "setup.install" }, Agent: agent.Agent{ID: "chat", Model: agent.Model{Ref: "test", Runtime: "fixture"}, Tools: []string{"setup.install"}, Budget: agent.Budget{MaxToolCalls: 4, MaxAttempts: 2}}}
	role.Bind(r, nil)
	sqltest.Require(t, r.DeclareTools(ctx, false))
	runner := external.NewRunner(external.Deps{Name: "fixture", Driver: d, Server: toolserver.Server{}, Log: &agent.MemoryLog{}})
	_, err := runner.Run(ctx, &r.Agent, agent.RunInput{RunID: work.ID, Input: []agent.Item{agent.Text("user", work.Text)}}, nil)
	sqltest.Require(t, err)
}

func checkInstallApproval(t *testing.T, db *sqlite.Store, registry *tools.Registry, next w.Work) {
	t.Helper()
	ctx := t.Context()
	c := tool.Call{ToolCall: llm.ToolCall{ID: "follow", Name: "setup.install", Arguments: `{"item":"browser"}`}, Step: 1}
	a, ok, err := registry.ApprovalFor(ctx, next, c.Step, c)
	if err != nil || !ok || !a.Setup() {
		t.Fatal(a, err)
	}
	a.Arguments = c.Arguments
	current, err := db.PermissionSnapshot(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, db.SetPermissionDefaults(ctx, permission.DefaultsChange{Revision: current.Revision, Level: permission.LevelAsk}))
	d := approval.NewConfiguredDispatcher(db, permission.ApprovalReviewers{}, security.DefaultSecurityConfig().Approval)
	cp := agent.Checkpoint{Version: 1, PendingStep: 1, Pending: []llm.ToolCall{c.ToolCall}, InFlight: &agent.InFlightCall{ID: c.ID}}
	auth, err := d.PrepareDispatch(ctx, next, a, cp)
	sqltest.Require(t, err)
	list, err := db.Approvals(ctx, next.SessionID, "", 10)
	sqltest.Require(t, err)
	if auth.Result != permission.AskUser || len(list.Pending) != 1 || list.Pending[0].WorkID != next.ID || list.Pending[0].Action != c.Name {
		t.Fatal("wrong approval owner", auth, list)
	}
}

func TestSupersededInstallDelivery(t *testing.T) {
	for _, mode := range []string{"completed", "intermediate", "cancelled by user", "expired", "superseded", "failed turn", "cancelled turn"} {
		t.Run(mode, func(t *testing.T) {
			db, ctx := sqltest.Database(t)
			session, err := db.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			submit := func(sid, text string) {
				_, err := db.Submit(ctx, w.Submission{Kind: "chat", SessionID: sid, Text: text})
				sqltest.Require(t, err)
			}
			claim := func() w.Work {
				out, err := db.Claim(ctx, "fixture", time.Minute)
				sqltest.Require(t, err)
				return out
			}
			submit(session.ID, "安装好后告诉我")
			parent := claim()
			fact := setup.InstallResult{Item: "connector:sample", State: "failed", Reason: "下载中断"}
			sqltest.Require(t, db.WaitForConnector(ctx, parent, setup.InstallWaitPrefix+fact.Item, ""))
			sqltest.Require(t, db.Finish(ctx, parent, "正在准备。", ""))
			sqltest.Require(t, db.ResumeInstallChat(ctx, setup.InstallWait{WorkID: parent.ID, ItemID: fact.Item, Result: fact}))
			resume := claim()
			switch mode {
			case "completed":
				sqltest.Require(t, db.Finish(ctx, resume, "下载中断。", ""))
			case "intermediate":
				sqltest.Require(t, db.PublishIntermediateMessage(ctx, resume, 1, "下载中断。"))
			case "cancelled by user":
				sqltest.Require(t, db.CancelWork(ctx, resume.ID))
			default:
				sqltest.Require(t, sqltest.RecordTrace(db, ctx, resume, sqltest.RunFixture{Active: true, Messages: []agent.Item{agent.Text("user", resume.Text)}}))
			}
			submit(session.ID, "新问题")
			if mode == "expired" {
				_, err = db.Pool.ExecContext(ctx, "UPDATE work_items SET terminalized_at=datetime('now','-25 hours') WHERE work_id=?", resume.ID)
				sqltest.Require(t, err)
			}
			next := claim()
			if next.Text != "新问题" || next.UserRequest() != next.Text || next.ApprovalSubject().Purpose != next.Text || next.ParentID != "" || next.ConnectorContinuation != "" {
				t.Fatal(next.Submission)
			}
			if mode == "completed" || mode == "intermediate" || mode == "cancelled by user" || mode == "expired" {
				if len(next.PendingInstalls) != 0 {
					t.Fatal(next.PendingInstalls)
				}
				return
			}
			encoded, _ := json.Marshal(fact)
			registry := tools.New(db, nil, nil, nil, nil, nil)
			check := func(turn w.Work) {
				t.Helper()
				if len(turn.PendingInstalls) != 1 || turn.PendingInstalls[0].Result != fact || turn.PendingInstalls[0].WorkID != resume.ID {
					t.Fatal(turn.PendingInstalls)
				}
				for _, persistent := range []bool{false, true} {
					checkInstallContext(t, db, registry, turn, string(encoded), persistent)
				}
			}
			check(next)
			if mode != "superseded" {
				if mode == "failed turn" {
					sqltest.Require(t, db.Finish(ctx, next, "", "未完成"))
				} else {
					sqltest.Require(t, db.CancelWork(ctx, next.ID))
				}
				side, err := db.CreateSession(ctx, chat.SessionInput{Kind: chat.SessionSideChat, Title: "另一个会话"})
				sqltest.Require(t, err)
				submit(side.ID, "旁聊")
				other := claim()
				if len(other.PendingInstalls) != 0 {
					t.Fatal("installation crossed sessions")
				}
				sqltest.Require(t, db.Finish(ctx, other, "好的。", ""))
				submit(session.ID, "继续")
				next = claim()
				check(next)
			}
			sqltest.Require(t, db.Finish(ctx, next, "新问题的回答。下载中断。", ""))
			submit(session.ID, "再问")
			if again := claim(); len(again.PendingInstalls) != 0 {
				t.Fatal("duplicate", again.PendingInstalls)
			}
		})
	}
}
