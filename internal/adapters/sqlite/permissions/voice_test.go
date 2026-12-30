package permissions_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	exec "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	process "github.com/dearsprout/sprout/internal/features/process/contract"
	v "github.com/dearsprout/sprout/internal/features/voice/contract"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	security "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

func voiceFixture(t *testing.T) (*sqlite.Store, context.Context, v.Session, w.Work) {
	t.Helper()
	s, ctx := sqltest.Database(t)
	room, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	c := v.Session{SessionID: room.ID, CallID: record.NewID()}
	s.VoiceActive = func(session, call string) bool { return session == c.SessionID && call == c.CallID }
	sqltest.Require(t, s.BeginVoiceTranscript(ctx, c, v.Context{}))
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, v.Event{Type: "user.final", ItemID: "u", Text: "查一下"}))
	id, err := s.SubmitVoiceTask(ctx, c, "fn", "u", "brief")
	sqltest.Require(t, err)
	return s, ctx, c, sqltest.ClaimDelegationFixture(t, s, ctx, id)
}

func voiceCommand(t *testing.T, raw string) (p.Action, agent.Checkpoint, tool.Call) {
	t.Helper()
	cmd, err := exec.ParseCommand(raw)
	sqltest.Require(t, err)
	data, _ := json.Marshal(map[string]string{"command": raw})
	call := tool.Call{Step: 1, ToolCall: llm.ToolCall{ID: "cmd", Name: "process.exec", Arguments: string(data)}}
	cp := sqltest.Turn(json.RawMessage(`{"toolInFlight":"cmd"}`))
	cp.Pending, cp.PendingStep = []llm.ToolCall{call.ToolCall}, 1
	return p.Action{Category: p.Exec, Name: "process.exec", Origin: "local", Key: "1:cmd", Sensitive: true, ScopeID: "exec", Summary: raw, ExecReview: process.CommandReview(cmd), Arguments: call.Arguments, Digest: [32]byte(process.CallDigest(call))}, cp, call
}

func TestVoiceExecAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		want          p.Result
		reviews       int
	}{
		{"workspace", "touch checked", p.Allow, 0}, {"home", "du -sh ~", p.AskUser, 0}, {"secret", "cat .env.local", p.AskUser, 0},
		{"unknown", "cat", p.AskUser, 0}, {"denied", "df -h /", p.Deny, 0}, {"blocked", "touch a", p.Deny, 0},
		{"disconnected", "df -h /", p.Allow, 0}, {"race", "df -h /", p.Allow, 0}, {"wrong-call", "df -h /", p.Allow, 0},
		{"before-start", "df -h /", p.Allow, 0}, {"revoked", "df -h /", p.Allow, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx, c, work := voiceFixture(t)
			policy := security.DefaultSecurityConfig().Approval
			policy.Model.Enabled = true
			reviews := 0
			downgrade := func() {
				inv, err := s.PermissionInventory(ctx, p.Exec)
				sqltest.Require(t, err)
				sqltest.Require(t, s.SetExecPermission(ctx, p.RuleChange{Revision: inv.Revision, Mode: p.Deny}))
			}
			switch tc.name {
			case "blocked":
				policy.SensitiveActions = "block"
			case "denied":
				downgrade()
			case "wrong-call":
				work.VoiceCallID = "other"
			case "disconnected":
				s.VoiceActive = func(string, string) bool { return false }
			case "race":
				count := 0
				s.VoiceActive = func(string, string) bool { count++; return count == 1 }
			}
			dispatch := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{User: func(context.Context, p.UserReview) (p.Result, error) { reviews++; return p.AskUser, nil }}, policy)
			a, cp, call := voiceCommand(t, tc.command)
			auth, err := dispatch.PrepareDispatch(ctx, work, a, cp)
			sqltest.Require(t, err)
			if auth.Result != tc.want || reviews != tc.reviews || auth.ModelReviewID != "" {
				t.Fatal(auth, reviews)
			}
			if tc.want != p.Allow {
				return
			}
			if tc.name == "disconnected" || tc.name == "wrong-call" || tc.name == "race" {
				if auth.VoiceCallID != "" {
					t.Fatal("stale voice authority")
				}
				return
			}
			if auth.VoiceCallID != c.CallID {
				t.Fatal("no live receipt")
			}
			owner, err := s.RegisterProcess(ctx, work, call)
			sqltest.Require(t, err)
			switch tc.name {
			case "before-start":
				sqltest.Require(t, s.EndVoiceTranscript(ctx, c))
			case "revoked":
				downgrade()
			}
			started := false
			err = s.StartProcess(ctx, work, owner, call, func(context.Context) error { started = true; return nil })
			if tc.name == "before-start" || tc.name == "revoked" {
				if started || !errors.Is(err, record.ErrConflict) {
					t.Fatal("stale dispatch", err)
				}
			} else if err != nil || !started {
				t.Fatal("missing dispatch", err)
			}
		})
	}
}

func TestVoiceWebsiteAuthorizationAndScope(t *testing.T) {
	for _, tc := range []struct {
		name, rule string
		want       p.Result
		reviews    int
	}{
		{"open", "", p.Allow, 0}, {"search", "", p.Allow, 0}, {"read", "", p.Allow, 0}, {"browser-child", "", p.Allow, 0},
		{"browser-card", p.Ask, p.AskUser, 0}, {"deny", p.Deny, p.Deny, 0}, {"ask", p.Ask, p.AskUser, 0}, {"global", p.Allow, p.AskUser, 0},
		{"sensitive", p.Allow, p.AskUser, 0}, {"review", "", p.AskUser, 0}, {"ended", "", p.AskUser, 1}, {"text", "", p.AskUser, 1},
		{"ordinary-delegation", "", p.AskUser, 1}, {"silent", "", p.Deny, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx, c, root := voiceFixture(t)
			work := root
			if tc.rule != "" {
				setLevel(t, s, ctx, p.LevelAsk)
			}
			if tc.name == "ended" {
				sqltest.Require(t, s.EndVoiceTranscript(ctx, c))
			}
			if tc.name == "text" || tc.name == "ordinary-delegation" || tc.name == "silent" {
				sqltest.Require(t, s.Finish(ctx, root, "done", ""))
				sub, err := s.Submit(ctx, w.Submission{SessionID: c.SessionID, Text: "read"})
				sqltest.Require(t, err)
				work = sqltest.ClaimDelegationFixture(t, s, ctx, sub.ID)
			}
			if strings.HasPrefix(tc.name, "browser") || tc.name == "ordinary-delegation" {
				child, err := sqltest.SubmitDelegation(s, ctx, work, w.Submission{ID: record.NewID(), SessionID: c.SessionID, ParentID: work.ID, Kind: "subagent", Text: "Browse", DelegationRole: w.DelegationBrowser})
				sqltest.Require(t, err)
				work = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
				if work.ApprovalSubject().Exec || work.ApprovalSubject().Connectors || work.InteractiveChat() {
					t.Fatal("child gained chat permissions")
				}
			}
			if tc.name == "silent" {
				work.BackgroundSilent = true
			}
			if tc.name == "global" {
				snap, err := s.PermissionSnapshot(ctx)
				sqltest.Require(t, err)
				sqltest.Require(t, s.SetPermissionDefaults(ctx, p.DefaultsChange{Revision: snap.Revision, Websites: p.AskAlways, Connectors: p.AskAlways}))
			}
			const origin = "https://untested.example"
			if tc.rule != "" {
				_, err := s.Pool.ExecContext(ctx, "INSERT INTO permission_sites(origin,site_id,mode) VALUES(?,?,?)", origin, p.SiteID(origin), tc.rule)
				sqltest.Require(t, err)
			}
			run, err := s.CreateBrowserRun(ctx, browser.Run{ID: record.NewID(), SessionID: c.SessionID, WorkID: work.ID, Controller: browser.Assistant, Status: browser.Ready, Runtime: "cloud", ExpiresAt: time.Now().Add(time.Hour)})
			sqltest.Require(t, err)
			a := p.Action{Key: "1:web", Name: "browser.manage_windows", Navigation: true, WindowID: run.ID, Origin: origin, Summary: "访问网站", Digest: sha256.Sum256([]byte("web"))}
			switch tc.name {
			case "sensitive", "review", "search":
				a.Name = "browser.act"
				a.Navigation = false
				a.Sensitive = tc.name == "sensitive"
				a.ReviewRequired = tc.name == "review"
			case "read":
				a.Name = "browser.observe"
				a.Navigation = false
				a.Observe = true
			}
			reviews := 0
			d := approval.NewDispatcherWithReviewer(s, func(context.Context, p.WebsiteReview) (p.Result, error) { reviews++; return p.AskUser, nil })
			out, err := d.PrepareDispatch(ctx, work, a, sqltest.Turn(json.RawMessage(`{"toolInFlight":"web"}`)))
			sqltest.Require(t, err)
			if out.Result != tc.want || reviews != tc.reviews {
				t.Fatal(out, reviews)
			}
			if tc.want == p.Allow {
				ok, err := d.BrowserNavigationAllowed(ctx, c.SessionID, work.ID, run.ID, origin)
				if !ok || err != nil {
					t.Fatal("missing live navigation", err)
				}
				sqltest.Require(t, s.EndVoiceTranscript(ctx, c))
				if ok, _ := d.BrowserNavigationAllowed(ctx, c.SessionID, work.ID, run.ID, origin); ok {
					t.Fatal("window grant leaked past call")
				}
			}
			if tc.name == "sensitive" || tc.name == "browser-card" {
				r, err := s.VoiceTaskResult(ctx, c, root.ID)
				sqltest.Require(t, err)
				if r.Pending == nil || r.Pending.Oral || r.Pending.WorkID != work.ID {
					t.Fatal("missing card-only notice")
				}
				if s.RecordVoiceAnswer(ctx, c, *r.Pending, v.VoiceAnswer{ItemID: "answer"}) == nil {
					t.Fatal("voice approved screen-only card")
				}
			}
			if tc.name == "ask" || tc.name == "browser-card" || tc.name == "global" {
				r, err := s.VoiceTaskResult(ctx, c, root.ID)
				sqltest.Require(t, err)
				if r.Pending == nil {
					t.Fatal("expected a website card")
				}
				_, err = s.DecideApproval(ctx, r.Pending.ID, p.Decision{SessionID: c.SessionID, Revision: r.Pending.Revision, Decision: p.AllowOnce})
				sqltest.Require(t, err)
				retry := sqltest.ClaimDelegationFixture(t, s, ctx, work.ID)
				got, err := d.PrepareDispatch(ctx, retry, a, sqltest.Turn(json.RawMessage(`{"toolInFlight":"web"}`)))
				sqltest.Require(t, err)
				if got.Result != p.Allow || got.Approval == nil || reviews != 0 {
					t.Fatal("card did not authorize this dispatch", got, reviews)
				}
				if ok, _ := d.BrowserNavigationAllowed(ctx, c.SessionID, work.ID, run.ID, origin); ok {
					t.Fatal("card granted unattended navigation")
				}
			}
		})
	}
}
func TestUserReviewBoundToCall(t *testing.T) {
	for _, kind := range []string{"allow", "deny", "fault", "unknown", "timeout", "ask", "refused", "two", "change", "topic", "hangup", "ended during review", "revoked", "duplicate", "concurrent", "unknown scope", "write", "screen", "denied connector", "allowed connector", "site", "site denied", "sensitive"} {
		t.Run(kind, func(t *testing.T) {
			s, ctx, c, work := voiceFixture(t)
			a, cp, _ := voiceCommand(t, "cat .env")
			cfg := security.DefaultSecurityConfig().Approval
			cfg.Voice.Enabled = true
			cfg.Voice.Model = "fixture"
			switch kind {
			case "unknown scope":
				a, cp, _ = voiceCommand(t, "tail -f test.log")
			case "write", "screen", "denied connector", "allowed connector":
				a = p.Action{Category: p.Connectors, Name: "connector.invoke", ScopeID: p.SiteID("mail"), Origin: "mail", Key: "1:cmd", ConnectorMode: p.Ask, ExternalWrite: kind == "write", ScreenOnly: kind == "screen", Operation: "回复给星星"}
				if kind == "denied connector" {
					a.ConnectorMode = p.Deny
				}
				if kind == "allowed connector" {
					a.ConnectorMode = p.Allow
				}
			case "site", "site denied", "sensitive":
				a = p.Action{Category: p.Websites, Name: "browser.manage_windows", Key: "1:cmd", Origin: "https://ginkgo.example.org", WindowID: record.NewID(), Navigation: true, Sensitive: kind == "sensitive"}
				mode := p.Ask
				if kind == "site denied" {
					mode = p.Deny
				}
				_, err := s.Pool.ExecContext(ctx, "INSERT INTO permission_sites(origin,site_id,mode) VALUES(?,?,?)", a.Origin, p.SiteID(a.Origin), mode)
				sqltest.Require(t, err)
			}
			var logs bytes.Buffer
			var seen []p.UserReview
			d := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{Voice: func(_ context.Context, in p.UserReview) (p.Result, error) {
				seen = append(seen, in)
				if in.Operation == "" || len(in.Conversation) == 0 || in.Conversation[0].Text != "查一下" {
					t.Fatal(in)
				}
				if len(seen) == 1 && (in.Question != "" || len(in.Conversation) != 1) {
					t.Fatal(in)
				}
				switch kind {
				case "timeout":
					return p.Allow, context.DeadlineExceeded
				case "fault":
					return "", errors.New("private")
				case "unknown":
					return "invalid", nil
				case "deny":
					return p.Deny, nil
				case "revoked":
					snap, err := s.PermissionSnapshot(ctx)
					sqltest.Require(t, err)
					sqltest.Require(t, s.SetExecPermission(ctx, p.RuleChange{Revision: snap.Revision, Mode: p.Deny}))
				case "ended during review":
					sqltest.Require(t, s.EndVoiceTranscript(ctx, c))
				case "two", "topic":
					return p.AskUser, nil
				case "change":
					if len(seen) < 3 {
						return p.AskUser, nil
					}
				case "ask", "refused", "duplicate", "concurrent", "hangup":
					if len(seen) == 1 {
						return p.AskUser, nil
					}
					if kind == "refused" {
						return p.Deny, nil
					}
				}
				return p.Allow, nil
			}}, cfg)
			d.SetAuditLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
			run := func() p.Authorization {
				got, err := d.PrepareDispatch(ctx, work, a, cp)
				sqltest.Require(t, err)
				return got
			}
			got := run()
			cards := func() int {
				list, err := s.Approvals(ctx, c.SessionID, "", 10)
				sqltest.Require(t, err)
				return len(list.Pending)
			}
			if strings.Contains(logs.String(), "查一下") || strings.Contains(logs.String(), ".env") || strings.Contains(logs.String(), "private") {
				t.Fatal(logs.String())
			}
			switch kind {
			case "site", "screen", "sensitive", "denied connector", "allowed connector", "site denied":
				want := p.Result(p.AskUser)
				if kind == "denied connector" {
					want = p.Deny
				}
				if kind == "allowed connector" || kind == "site" || kind == "site denied" {
					want = p.Allow
				}
				if len(seen) != 0 || got.Result != want {
					t.Fatal(got, seen)
				}
				return
			case "fault", "timeout", "unknown", "ended during review":
				if got.Result != p.AskUser || cards() != 1 {
					t.Fatal(got)
				}
				return
			case "deny", "revoked":
				if got.Result != p.Deny || cards() != 0 {
					t.Fatal(got)
				}
				return
			case "allow", "unknown scope":
				if got.Result != p.Allow || got.ModelReviewID == "" || cards() != 0 {
					t.Fatal(got)
				}
				if run().Result != p.Deny || len(seen) != 1 || cards() != 0 {
					t.Fatal("duplicate dispatch")
				}
				sqltest.Require(t, s.EndVoiceTranscript(ctx, c))
				if retry := run(); retry.Reason != "consumed" || retry.Result != p.Deny || cards() != 0 {
					t.Fatal("reissued after hangup", retry)
				}
				return
			}
			if got.Result != p.AskUser || cards() != 0 {
				t.Fatal("card before answer", got)
			}
			answer := func(id, text string) {
				r, err := s.VoiceTaskResult(ctx, c, work.ID)
				sqltest.Require(t, err)
				if r.Pending == nil || !r.Pending.Oral {
					t.Fatal("missing question", r)
				}
				if kind == "hangup" {
					sqltest.Require(t, s.EndVoiceTranscript(ctx, c))
					work = sqltest.ClaimDelegationFixture(t, s, ctx, work.ID)
					return
				}
				sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, v.Event{Type: "assistant.final", ResponseID: "q" + id, Text: "我照这个来？"}))
				sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, v.Event{Type: "user.final", ItemID: id, Text: text}))
				if kind == "duplicate" {
					sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, v.Event{Type: "user.final", ItemID: id, Text: "重复到达的不同文本"}))
				}
				f := func() error {
					return s.RecordVoiceAnswer(ctx, c, *r.Pending, v.VoiceAnswer{ItemID: id, ResponseID: "q" + id, Interrupted: true})
				}
				if kind == "concurrent" {
					var group sync.WaitGroup
					results := make(chan error, 2)
					for range 2 {
						group.Go(func() { results <- f() })
					}
					group.Wait()
					if (<-results == nil) == (<-results == nil) {
						t.Fatal("answer count")
					}
				} else {
					sqltest.Require(t, f())
				}
				if f() == nil {
					t.Fatal("answer reused")
				}
				work = sqltest.ClaimDelegationFixture(t, s, ctx, work.ID)
			}
			reply := map[string]string{"topic": "今天天气呢", "change": "改成看 .env.demo", "refused": "算了", "two": "你说什么"}[kind]
			if reply == "" {
				reply = "是这个意思，来吧"
			}
			answer("answer", reply)
			got = run()
			if kind == "hangup" {
				if got.Result != p.AskUser || cards() != 1 || len(seen) != 1 {
					t.Fatal(got, seen)
				}
				return
			}
			if len(seen) != 2 || len(seen[1].Conversation) != 3 || seen[1].Question != "我照这个来？" || !seen[1].QuestionInterrupted || seen[1].Conversation[2].Text != reply {
				t.Fatal(seen)
			}
			if kind == "refused" {
				if got.Result != p.Deny || got.UserReply != reply {
					t.Fatal(got)
				}
				return
			}
			if kind == "two" || kind == "topic" || kind == "change" {
				if got.Reason != "voice_clarify" || got.UserReply != reply || cards() != 0 {
					t.Fatal(got)
				}
				if kind == "topic" {
					return
				}
				if kind == "change" {
					a, cp, _ = voiceCommand(t, "cat .env.demo")
				}
				a.Key = "2:next"
				cp.PendingStep = 2
				cp.Pending[0].ID = "next"
				cp.InFlight.ID = "next"
				a.Digest = [32]byte(process.CallDigest(tool.Call{Step: 2, ToolCall: cp.Pending[0]}))
				got = run()
				if kind == "two" {
					if got.Result != p.AskUser || cards() != 0 {
						t.Fatal(got)
					}
					answer("again", "没听懂")
					if run().Result != p.AskUser || cards() != 1 {
						t.Fatal("no fallback after two")
					}
					return
				}
				if len(seen) != 3 || seen[2].Question != "" || !strings.Contains(seen[2].Operation, ".env.demo") || len(seen[2].Conversation) != 3 {
					t.Fatal(seen)
				}
			}
			if got.Result != p.Allow || got.ModelReviewID == "" || cards() != 0 {
				t.Fatal(got)
			}
		})
	}
}

func TestVoiceWaitAllowsIndependentTaskWithoutReusingAnswer(t *testing.T) {
	s, ctx, c, first := voiceFixture(t)
	a, cp, _ := voiceCommand(t, "cat .env")
	cfg := security.DefaultSecurityConfig().Approval
	cfg.Voice.Enabled = true
	d := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{Voice: func(_ context.Context, in p.UserReview) (p.Result, error) {
		if in.Question == "" {
			return p.AskUser, nil
		}
		if in.Conversation[0].Text != "查一下" || in.Conversation[len(in.Conversation)-1].Text != "就看这个文件" {
			t.Fatal("unrelated turns", in.Conversation)
		}
		return p.Allow, nil
	}}, cfg)
	ask := func(work w.Work) v.PendingApproval {
		got, err := d.PrepareDispatch(ctx, work, a, cp)
		sqltest.Require(t, err)
		if got.Result != p.AskUser {
			t.Fatal(got)
		}
		r, err := s.VoiceTaskResult(ctx, c, work.ID)
		sqltest.Require(t, err)
		if r.Pending == nil || !r.Pending.Oral {
			t.Fatal("no question")
		}
		return *r.Pending
	}
	q1 := ask(first)
	status, err := s.AssistantStatus(ctx, c.SessionID)
	sqltest.Require(t, err)
	if status.AwaitingApprovalCount != 0 {
		t.Fatal("oral wait reported as card")
	}
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, v.Event{Type: "user.final", ItemID: "other", Text: "另一个任务"}))
	id, err := s.SubmitVoiceTask(ctx, c, "other", "other", "看看另一个")
	sqltest.Require(t, err)
	second, err := s.Claim(ctx, "independent", time.Minute)
	sqltest.Require(t, err)
	if second.ID != id {
		t.Fatal("question blocked new task", second.ID)
	}
	q2 := ask(second)
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, v.Event{Type: "assistant.final", ResponseID: "r", Text: "看这个文件吗"}))
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, c, v.Event{Type: "user.final", ItemID: "ans", Text: "就看这个文件"}))
	reply := v.VoiceAnswer{ItemID: "ans", ResponseID: "r"}
	sqltest.Require(t, s.RecordVoiceAnswer(ctx, c, q1, reply))
	if err = s.RecordVoiceAnswer(ctx, c, q2, reply); err == nil {
		t.Fatal("same transcript used for two tasks")
	}
	first = sqltest.ClaimDelegationFixture(t, s, ctx, first.ID)
	got, err := d.PrepareDispatch(ctx, first, a, cp)
	sqltest.Require(t, err)
	if got.Result != p.Allow {
		t.Fatal(got)
	}
}
