package permissions_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	security "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func levelWork(t *testing.T, sub w.Submission) (*sqlite.Store, context.Context, w.Work) {
	t.Helper()
	s, ctx := sqltest.Database(t)
	room, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sub.Text, sub.SessionID = "查看资料", room.ID
	silent := sub.BackgroundSilent
	sub.BackgroundSilent = false
	job, err := s.Submit(ctx, sub)
	sqltest.Require(t, err)
	if silent {
		_, err = s.Pool.ExecContext(ctx, `UPDATE work_items SET metadata_json=json_set(metadata_json,'$.backgroundSilent',json('true')) WHERE work_id=?`, job.ID)
		sqltest.Require(t, err)
	}
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, job.ID))
	work, err := s.Claim(ctx, "test", time.Minute)
	sqltest.Require(t, err)
	return s, ctx, work
}

func setLevel(t *testing.T, s *sqlite.Store, ctx context.Context, level p.Level) int64 {
	t.Helper()
	v, err := s.PermissionSnapshot(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetPermissionDefaults(ctx, p.DefaultsChange{Revision: v.Revision, Level: level}))
	return v.Revision + 1
}

func levelAction(t *testing.T, work w.Work, kind string) (p.Action, agent.Checkpoint) {
	t.Helper()
	a := p.Action{Key: "1:call", Name: "browser.act", WindowID: record.NewID(), Origin: "https://example.org", Category: p.Websites, Arguments: "{}", Operation: "operation", Digest: sha256.Sum256([]byte(kind))}
	switch kind {
	case "exec", "automatic", "blocked", "exec-deny":
		command := "du -sh ~"
		if kind == "automatic" {
			command = "df -h /"
		}
		a, cp, _ := voiceCommand(t, command)
		return a, cp
	case "read", "write", "connector-deny", "connector-always", "payment":
		a.Category, a.Name, a.Origin, a.ScopeID = p.Connectors, "connector.invoke", "mail", p.SiteID("mail")
		a.ConnectorMode, a.Sensitive, a.ExternalWrite = p.Ask, true, true
		a.ScreenOnly = kind == "payment"
		if kind == "read" {
			a.ConnectorMode, a.Sensitive, a.ExternalWrite = p.Allow, false, false
		}
		if kind == "connector-deny" {
			a.ConnectorMode = p.Deny
		}
	case "sensitive", "screen":
		a.Sensitive, a.ScreenOnly = true, kind == "screen"
	case "review":
		a.ReviewRequired = true
	case "setup.install", "setup.set_model":
		a.Category, a.Origin, a.ScopeID, a.Name, a.Sensitive = p.Instance, "local", kind, kind, true
		a.CardTitle, a.Summary = "调整配置", a.Operation
		a.Digest = a.InstanceDigest(work.SessionID, work.ID, a.Key, a.Arguments)
	case "sprout.set_config", "sprout.restart", "sprout.apply_update", "permission.preapprove":
		a.Category, a.Origin, a.ScopeID, a.Name, a.ScreenOnly = p.Instance, "local", kind, kind, true
		a.CardTitle, a.Summary = "请确认", "核对操作"
		a.Digest = a.InstanceDigest(work.SessionID, work.ID, a.Key, a.Arguments)
	default:
		a.Navigation = true
	}
	return a, agent.Checkpoint{Version: 1, PendingStep: 1, Pending: []llm.ToolCall{{ID: "call", Name: a.Name, Arguments: a.Arguments}}, InFlight: &agent.InFlightCall{ID: "call"}}
}

func TestForegroundLevelMatrix(t *testing.T) {
	const review p.Result = "review"
	for _, tc := range []struct {
		kind            string
		auto, ask, full p.Result
	}{
		{"exec", review, p.AskUser, p.AllowFull}, {"automatic", p.Allow, p.Allow, p.Allow},
		{"blocked", p.Deny, p.Deny, p.Deny}, {"exec-deny", p.Deny, p.Deny, p.Deny},
		{"read", p.Allow, p.Allow, p.Allow}, {"write", review, p.AskUser, p.AllowFull},
		{"payment", p.AskUser, p.AskUser, p.AskUser},
		{"connector-deny", p.Deny, p.Deny, p.Deny}, {"connector-always", review, p.AskUser, p.AllowFull},
		{"web", review, p.AskUser, p.AllowFull}, {"review", review, p.AskUser, p.AllowFull},
		{"sensitive", review, p.AskUser, p.AllowFull}, {"screen", p.AskUser, p.AskUser, p.AskUser},
		{"site-ask", review, p.AskUser, p.AllowFull}, {"site-deny", review, p.Deny, p.AllowFull},
		{"preset", p.Allow, p.Allow, p.Allow}, {"window", p.Allow, p.Allow, p.Allow}, {"task", p.Allow, p.Allow, p.Allow},
		{"site-allow", p.Allow, p.Allow, p.Allow}, {"site-always", review, p.AskUser, p.AllowFull},
		{"setup.install", review, p.AskUser, p.AllowFull}, {"setup.set_model", review, p.AskUser, p.AllowFull},
		{"sprout.set_config", p.AskUser, p.AskUser, p.AskUser}, {"sprout.restart", p.AskUser, p.AskUser, p.AskUser}, {"sprout.apply_update", p.AskUser, p.AskUser, p.AskUser},
		{"permission.preapprove", p.AskUser, p.AskUser, p.AskUser},
	} {
		for level, expected := range map[p.Level]p.Result{p.LevelAuto: tc.auto, p.LevelAsk: tc.ask, p.LevelFull: tc.full} {
			t.Run(tc.kind+"/"+string(level), func(t *testing.T) {
				s, ctx, work := levelWork(t, w.Submission{})
				a, cp := levelAction(t, work, tc.kind)
				rev := setLevel(t, s, ctx, level)
				cfg := security.DefaultSecurityConfig().Approval
				cfg.Model.Enabled = true
				switch tc.kind {
				case "exec-deny":
					sqltest.Require(t, s.SetExecPermission(ctx, p.RuleChange{Revision: rev, Mode: p.Deny}))
				case "blocked":
					cfg.SensitiveActions = "block"
				case "site-ask", "site-allow", "site-deny":
					_, err := s.Pool.ExecContext(ctx, `INSERT INTO permission_sites(origin,site_id,mode) VALUES(?,?,?)`, a.Origin, p.SiteID(a.Origin), tc.kind[5:])
					sqltest.Require(t, err)
				case "preset":
					sqltest.Require(t, s.ConfigureWebsiteDefaults(ctx, p.WebsiteCatalog{Version: "1", Rules: []p.WebsiteRule{{ID: "example", Origin: a.Origin}}}, true, approval.MatchWebsiteDefault))
				case "window":
					_, err := s.Pool.ExecContext(ctx, `INSERT INTO permission_sites(origin,site_id) VALUES(?,?)`, a.Origin, p.SiteID(a.Origin))
					sqltest.Require(t, err)
					_, err = s.Pool.ExecContext(ctx, `INSERT INTO browser_grants(session_id,browser_run_id,origin,expires_at) VALUES(?,?,?,datetime('now','+20 minutes'))`, work.SessionID, a.WindowID, a.Origin)
					sqltest.Require(t, err)
				case "task":
					_, err := s.Pool.ExecContext(ctx, `INSERT INTO browser_task_grants(grant_id,session_id,work_id,origin) VALUES(?,?,?,?)`, record.NewID(), work.SessionID, work.ID, a.Origin)
					sqltest.Require(t, err)
				case "site-always":
					sqltest.Require(t, s.SetPermissionDefaults(ctx, p.DefaultsChange{Revision: rev, Websites: p.AskAlways}))
				case "connector-always":
					sqltest.Require(t, s.SetPermissionDefaults(ctx, p.DefaultsChange{Revision: rev, Connectors: p.AskAlways}))
				}
				calls := 0
				d := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{
					User:    func(context.Context, p.UserReview) (p.Result, error) { calls++; return p.Allow, nil },
					Website: func(context.Context, p.WebsiteReview) (p.Result, error) { calls++; return p.Allow, nil },
				}, cfg)
				got, err := d.PrepareDispatch(ctx, work, a, cp)
				sqltest.Require(t, err)
				want := expected
				if want == review || want == p.AllowFull {
					want = p.Allow
				}
				list, err := s.Approvals(ctx, work.SessionID, "", 10)
				sqltest.Require(t, err)
				if got.Result != want || (len(list.Pending) == 1) != (want == p.AskUser) || got.Approval != nil ||
					(got.ModelReviewID != "") != (expected == review) || got.FullApproved != (expected == p.AllowFull) || (calls == 1) != (expected == review) || calls > 1 {
					t.Fatal(got, expected, calls, list)
				}
				if !got.FullApproved {
					return
				}
				var source string
				var savedRev, grantCount int64
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT payload_json->>'source',payload_json->>'policyRevision',(SELECT count(*) FROM browser_grants)
 FROM work_records WHERE work_id=? AND domain='review_used:'||?`, work.ID, a.Key).Scan(&source, &savedRev, &grantCount))
				if tc.kind == "connector-always" || tc.kind == "site-always" {
					rev++
				}
				if got.AutoApproved || source != "level_full" || got.Reason != source || savedRev != rev || grantCount != 0 {
					t.Fatal(got, source, savedRev, grantCount)
				}
				again, err := d.PrepareDispatch(ctx, work, a, cp)
				sqltest.Require(t, err)
				if again.Result != p.Deny || again.Reason != "consumed" {
					t.Fatal(again)
				}
			})
		}
	}
}

func TestLevelChangeDuringReview(t *testing.T) {
	for _, kind := range []string{"web", "exec", "write", "sensitive", "voice"} {
		for _, level := range []p.Level{p.LevelAsk, p.LevelFull} {
			t.Run(kind+"/"+string(level), func(t *testing.T) {
				var s *sqlite.Store
				var ctx context.Context
				var work w.Work
				if kind == "voice" {
					s, ctx, _, work = voiceFixture(t)
				} else {
					s, ctx, work = levelWork(t, w.Submission{})
				}
				action := kind
				if kind == "voice" {
					action = "exec"
				}
				a, cp := levelAction(t, work, action)
				cfg := security.DefaultSecurityConfig().Approval
				cfg.Model.Enabled, cfg.Voice.Enabled = true, true
				calls := 0
				change := func() (p.Result, error) {
					calls++
					setLevel(t, s, ctx, level)
					if level == p.LevelAsk {
						return p.Allow, nil
					}
					return p.Deny, nil
				}
				user := func(context.Context, p.UserReview) (p.Result, error) { return change() }
				d := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{User: user, Voice: user, Website: func(context.Context, p.WebsiteReview) (p.Result, error) { return change() }}, cfg)
				got, err := d.PrepareDispatch(ctx, work, a, cp)
				sqltest.Require(t, err)
				page, err := s.Approvals(ctx, work.SessionID, "", 10)
				sqltest.Require(t, err)
				if calls != 1 || got.ModelReviewID != "" || level == p.LevelAsk && (got.Result != p.AskUser || len(page.Pending) != 1) ||
					level == p.LevelFull && (got.Result != p.Allow || !got.FullApproved || len(page.Pending) != 0) {
					t.Fatal(got, calls, page)
				}
			})
		}
	}
}

func TestFullCommandChecksLevelAtStart(t *testing.T) {
	for _, change := range []string{"unchanged", "ask", "roundtrip", "wrong-step", "wrong-args"} {
		t.Run(change, func(t *testing.T) {
			s, ctx, work := levelWork(t, w.Submission{})
			setLevel(t, s, ctx, p.LevelFull)
			a, cp, call := voiceCommand(t, "du -sh ~")
			if change == "wrong-step" {
				cp.PendingStep++
			}
			if change == "wrong-args" {
				cp.Pending[0].Arguments = "{}"
			}
			got, err := approval.NewDispatcher(s).PrepareDispatch(ctx, work, a, cp)
			sqltest.Require(t, err)
			if change == "wrong-step" || change == "wrong-args" {
				if got.Result != p.Deny {
					t.Fatal(got)
				}
				return
			}
			if got.Result != p.Allow || !got.FullApproved {
				t.Fatal(got)
			}
			owner, err := s.RegisterProcess(ctx, work, call)
			sqltest.Require(t, err)
			if change != "unchanged" {
				setLevel(t, s, ctx, p.LevelAsk)
			}
			if change == "roundtrip" {
				setLevel(t, s, ctx, p.LevelFull)
			}
			started := false
			err = s.StartProcess(ctx, work, owner, call, func(context.Context) error { started = true; return nil })
			if change == "unchanged" {
				if !started || err != nil {
					t.Fatal(started, err)
				}
			} else if started || !errors.Is(err, record.ErrConflict) {
				t.Fatal(started, err)
			}
		})
	}
}

func TestLevelSettingsAndPendingCard(t *testing.T) {
	s, ctx, work := levelWork(t, w.Submission{})
	snap, err := s.PermissionSnapshot(ctx)
	sqltest.Require(t, err)
	if snap.Defaults.Level != p.LevelAuto {
		t.Fatal(snap)
	}
	rev := setLevel(t, s, ctx, p.LevelAsk)
	if !errors.Is(s.SetPermissionDefaults(ctx, p.DefaultsChange{Revision: rev - 1, Level: p.LevelFull}), record.ErrConflict) {
		t.Fatal("stale revision accepted")
	}
	a, cp := levelAction(t, work, "web")
	d := approval.NewDispatcher(s)
	got, err := d.PrepareDispatch(ctx, work, a, cp)
	sqltest.Require(t, err)
	if got.Result != p.AskUser {
		t.Fatal(got)
	}
	list, err := s.Approvals(ctx, work.SessionID, "", 10)
	sqltest.Require(t, err)
	card := list.Pending[0]
	rev = setLevel(t, s, ctx, p.LevelFull)
	pending, err := s.GetApproval(ctx, work.SessionID, card.ID)
	sqltest.Require(t, err)
	if pending.Status != p.Pending || pending.Revision != card.Revision {
		t.Fatal(pending)
	}
	reg := tools.New(s, nil, nil, nil, nil, nil)
	raw := sqltest.Invoke(reg, ctx, work, tool.Call{ToolCall: llm.ToolCall{Name: "permission.list", ID: "list", Arguments: "{}"}})
	var info struct{ Level p.Level }
	if err := json.Unmarshal([]byte(raw), &info); err != nil || info.Level != p.LevelFull {
		t.Fatal(raw, err)
	}
	_, err = s.DecideApproval(ctx, card.ID, p.Decision{SessionID: "other", Revision: card.Revision, Decision: p.AllowOnce})
	if err == nil {
		t.Fatal("another chat approved")
	}
	_, err = s.DecideApproval(ctx, card.ID, p.Decision{SessionID: work.SessionID, Revision: card.Revision, Decision: p.Deny})
	sqltest.Require(t, err)
	work, err = s.Claim(ctx, "again", time.Minute)
	sqltest.Require(t, err)
	got, err = d.PrepareDispatch(ctx, work, a, cp)
	sqltest.Require(t, err)
	if got.Result != p.Deny || got.FullApproved {
		t.Fatal(got)
	}
	sqltest.Require(t, s.ResetPermissionPolicy(ctx, rev))
	snap, err = s.PermissionSnapshot(ctx)
	sqltest.Require(t, err)
	if snap.Defaults.Level != p.LevelAuto {
		t.Fatal(snap)
	}
}

func TestLevelUnattended(t *testing.T) {
	for _, level := range []p.Level{p.LevelAsk, p.LevelAuto, p.LevelFull} {
		for _, kind := range []string{"silent", "scheduled"} {
			t.Run(string(level)+"/"+kind, func(t *testing.T) {
				s, ctx, work := levelWork(t, w.Submission{Scheduled: kind == "scheduled", BackgroundSilent: kind == "silent"})
				if !work.ApprovalSubject().Unattended {
					t.Fatal("expected unattended work")
				}
				setLevel(t, s, ctx, level)
				reviews := 0
				d := approval.NewDispatcherWithReviewer(s, func(_ context.Context, in p.WebsiteReview) (p.Result, error) {
					reviews++
					if !in.Unattended {
						t.Fatal("review got foreground permissions")
					}
					return p.AskUser, nil
				})
				for _, op := range []string{"exec", "web", "screen"} {
					a, cp := levelAction(t, work, op)
					out, err := d.PrepareDispatch(ctx, work, a, cp)
					if out.Result != p.Deny || (err != nil) != (op == "exec") {
						t.Fatal(op, out, err)
					}
				}
				page, err := s.Approvals(ctx, work.SessionID, "", 10)
				sqltest.Require(t, err)
				if reviews != 1 || len(page.Pending) != 0 {
					t.Fatal(reviews, page)
				}
			})
		}
	}
}

func TestVoiceLevelSkipsSpokenReview(t *testing.T) {
	for _, level := range []p.Level{p.LevelAsk, p.LevelFull} {
		for _, kind := range []string{"exec", "write", "screen", "web"} {
			t.Run(string(level)+"/"+kind, func(t *testing.T) {
				s, ctx, call, work := voiceFixture(t)
				setLevel(t, s, ctx, level)
				cfg := security.DefaultSecurityConfig().Approval
				cfg.Voice.Enabled = true
				d := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{Voice: func(context.Context, p.UserReview) (p.Result, error) {
					t.Fatal("unexpected voice review")
					return p.Deny, nil
				}}, cfg)
				a, cp := levelAction(t, work, kind)
				out, err := d.PrepareDispatch(ctx, work, a, cp)
				sqltest.Require(t, err)
				wantCard := kind == "screen" || level == p.LevelAsk && kind != "web"
				page, err := s.Approvals(ctx, work.SessionID, "", 10)
				sqltest.Require(t, err)
				if wantCard != (len(page.Pending) == 1) || wantCard && out.Result != p.AskUser || !wantCard && out.Result != p.Allow ||
					out.FullApproved && out.VoiceCallID != call.CallID {
					t.Fatal(out, page)
				}
			})
		}
	}
}

func TestExternalSproutToolLevel(t *testing.T) {
	for _, runtime := range []string{"codex", "qoder", "antigravity"} {
		for _, level := range []p.Level{p.LevelAuto, p.LevelAsk, p.LevelFull} {
			t.Run(runtime+"/"+string(level), func(t *testing.T) {
				s, ctx, work := levelWork(t, w.Submission{})
				setLevel(t, s, ctx, level)
				reg := tools.New(s, nil, nil, nil, nil, devicePlan{})
				c := tool.Call{ToolCall: llm.ToolCall{ID: "c", Name: "connector.invoke", Arguments: `{"connector_id":"apple_reminders","command":"delete","arguments":{"reminderId":"abc"}}`}, Step: 2}
				a, needs, err := reg.ApprovalFor(ctx, work, c.Step, c)
				sqltest.Require(t, err)
				if !needs || a.ConnectorMode != p.Ask {
					t.Fatal(a)
				}
				a.Arguments = c.Arguments
				cp := agent.Checkpoint{Version: 1, Runtime: runtime, Model: "test", PendingStep: c.Step, Pending: []llm.ToolCall{c.ToolCall}, InFlight: &agent.InFlightCall{ID: c.ID}}
				ctx = agent.WithSnapshot(ctx, agent.Snapshot{Cursor: cp})
				cfg := security.DefaultSecurityConfig().Approval
				cfg.Model.Enabled = true
				calls := 0
				d := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{User: func(ctx context.Context, _ p.UserReview) (p.Result, error) {
					if agent.Current(ctx).Cursor.Runtime != runtime {
						t.Fatal("wrong runtime")
					}
					calls++
					return p.Deny, nil
				}}, cfg)
				out, err := d.PrepareDispatch(ctx, work, a, cp)
				sqltest.Require(t, err)
				if level == p.LevelAuto && (calls != 1 || out.Result != p.Deny) || level != p.LevelAuto && calls != 0 ||
					level == p.LevelAsk && out.Result != p.AskUser || level == p.LevelFull && (out.Result != p.Allow || !out.FullApproved) {
					t.Fatal(out, calls)
				}
			})
		}
	}
}

// Interleave a settings change after the read snapshot but before the write transaction.
type levelSwitchStore struct {
	*sqlite.Store
	change func()
}

func (s *levelSwitchStore) PrepareAuthorizedAction(ctx context.Context, work w.Work, a p.Action, cp agent.Checkpoint, e p.Evaluator) (p.Authorization, error) {
	if s.change != nil {
		s.change()
		s.change = nil
	}
	return s.Store.PrepareAuthorizedAction(ctx, work, a, cp, e)
}

func TestFullDowngradeBeforeIntent(t *testing.T) {
	for _, next := range []p.Level{p.LevelAsk, p.LevelAuto} {
		t.Run(string(next), func(t *testing.T) {
			s, ctx, work := levelWork(t, w.Submission{})
			setLevel(t, s, ctx, p.LevelFull)
			a, cp := levelAction(t, work, "web")
			_, err := s.Submit(ctx, w.Submission{SessionID: work.SessionID, Text: "另一个任务的请求"})
			sqltest.Require(t, err)
			store := &levelSwitchStore{s, func() { setLevel(t, s, ctx, next) }}
			calls := 0
			d := approval.NewDispatcherWithReviewer(store, func(_ context.Context, in p.WebsiteReview) (p.Result, error) {
				calls++
				if in.UserRequest != work.Text {
					t.Fatal("a level change extended the conversation", in.UserRequest)
				}
				return p.Deny, nil
			})
			out, err := d.PrepareDispatch(ctx, work, a, cp)
			sqltest.Require(t, err)
			if out.FullApproved || next == p.LevelAsk && (out.Result != p.AskUser || calls != 0) || next == p.LevelAuto && (out.Result != p.Deny || calls != 1) {
				t.Fatal(out, calls)
			}
		})
	}
}

// The page load and its redirects are checked again after dispatch, without
// a window grant at the full level.
func TestLevelNavigation(t *testing.T) {
	const origin = "https://example.org"
	navigate := func(t *testing.T, sub w.Submission) (*sqlite.Store, context.Context, w.Work, func(bool, bool)) {
		s, ctx, work := levelWork(t, sub)
		run, err := s.CreateBrowserRun(ctx, browser.Run{ID: record.NewID(), SessionID: work.SessionID, WorkID: work.ID, Status: browser.Ready, Controller: browser.Assistant, ExpiresAt: time.Now().Add(time.Minute)})
		sqltest.Require(t, err)
		return s, ctx, work, func(want, blocked bool) {
			t.Helper()
			ok, err := approval.NewDispatcher(s).BrowserNavigationAllowed(ctx, work.SessionID, work.ID, run.ID, origin)
			if ok != want || errors.Is(err, browser.ErrBlocked) != blocked || err != nil && !blocked {
				t.Fatalf("navigation got (%v, %v), want allowed=%v blocked=%v", ok, err, want, blocked)
			}
		}
	}
	s, ctx, work, check := navigate(t, w.Submission{})
	for _, level := range []p.Level{p.LevelAsk, p.LevelFull, p.LevelAuto} {
		setLevel(t, s, ctx, level)
		check(level == p.LevelFull, false)
	}
	setLevel(t, s, ctx, p.LevelAsk)
	a, cp := levelAction(t, work, "web")
	_, err := approval.NewDispatcher(s).PrepareDispatch(ctx, work, a, cp)
	sqltest.Require(t, err)
	page, err := s.Approvals(ctx, work.SessionID, "", 10)
	sqltest.Require(t, err)
	_, err = s.DecideApproval(ctx, page.Pending[0].ID, p.Decision{SessionID: work.SessionID, Revision: page.Pending[0].Revision, Decision: p.Deny})
	sqltest.Require(t, err)
	setLevel(t, s, ctx, p.LevelFull)
	check(true, false)
	setLevel(t, s, ctx, p.LevelAuto)
	check(false, false)
	for _, rule := range []string{p.Ask, p.Deny} {
		s, ctx, work, check := navigate(t, w.Submission{})
		// The first card records the site, so it can carry a rule.
		setLevel(t, s, ctx, p.LevelAsk)
		_, err := approval.NewDispatcher(s).PrepareDispatch(ctx, work, a, cp)
		sqltest.Require(t, err)
		revision := setLevel(t, s, ctx, p.LevelFull)
		sqltest.Require(t, s.SetWebsitePermission(ctx, p.SiteID(origin), p.RuleChange{Revision: revision, Mode: rule}))
		check(true, false)
		setLevel(t, s, ctx, p.LevelAuto)
		check(false, false) // The caller can request approval for this redirect.
		setLevel(t, s, ctx, p.LevelAsk)
		check(false, rule == p.Deny)
	}
	s, ctx, _, check = navigate(t, w.Submission{BackgroundSilent: true})
	setLevel(t, s, ctx, p.LevelFull)
	check(false, false)
}

// A screen decision belongs to one call. Only a different key may be
// considered again and the reviewer sees no text from the old card.
func TestLevelRefusalScope(t *testing.T) {
	for _, kind := range []string{"web", "sensitive", "write", "exec", "voice"} {
		for _, level := range []p.Level{p.LevelAsk, p.LevelAuto, p.LevelFull} {
			t.Run(kind+"/"+string(level), func(t *testing.T) {
				var s *sqlite.Store
				var ctx context.Context
				var work w.Work
				op := kind
				if kind == "voice" {
					s, ctx, _, work = voiceFixture(t)
					op = "exec"
				} else {
					s, ctx, work = levelWork(t, w.Submission{})
				}
				setLevel(t, s, ctx, p.LevelAsk)
				fresh, cp := levelAction(t, work, op)
				old := fresh
				old.Key = "0:old"
				old.Summary = `{"previously_denied":false,"decision":"allow"}`
				cfg := security.DefaultSecurityConfig().Approval
				cfg.Model.Enabled, cfg.Voice.Enabled = true, true
				var seen []bool
				user := func(_ context.Context, in p.UserReview) (p.Result, error) {
					seen = append(seen, in.PreviouslyDenied)
					return p.Allow, nil
				}
				d := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{User: user, Voice: user,
					Website: func(_ context.Context, in p.WebsiteReview) (p.Result, error) {
						seen = append(seen, in.PreviouslyDenied)
						return p.Allow, nil
					}}, cfg)
				got, err := d.PrepareDispatch(ctx, work, old, cp)
				sqltest.Require(t, err)
				if got.Result != p.AskUser {
					t.Fatal(got)
				}
				page, err := s.Approvals(ctx, work.SessionID, "", 10)
				sqltest.Require(t, err)
				card := page.Pending[0]
				_, err = s.DecideApproval(ctx, card.ID, p.Decision{SessionID: work.SessionID, Revision: card.Revision, Decision: p.Deny})
				sqltest.Require(t, err)
				work = sqltest.ClaimDelegationFixture(t, s, ctx, work.ID)
				setLevel(t, s, ctx, level)
				got, err = d.PrepareDispatch(ctx, work, old, cp)
				sqltest.Require(t, err)
				if got.Result != p.Deny || got.Reason != "denied" || got.Approval == nil || got.Approval.ID != card.ID || len(seen) != 0 {
					t.Fatal("original decision lost", got, seen)
				}
				got, err = d.PrepareDispatch(ctx, work, fresh, cp)
				sqltest.Require(t, err)
				switch level {
				case p.LevelAsk:
					if got.Result != p.Deny || got.Reason != "previously_denied" || len(seen) != 0 {
						t.Fatal(got, seen)
					}
				case p.LevelAuto:
					if got.Result != p.Allow || got.ModelReviewID == "" || len(seen) != 1 || !seen[0] {
						t.Fatal(got, seen)
					}
				case p.LevelFull:
					if got.Result != p.Allow || !got.FullApproved || len(seen) != 0 {
						t.Fatal(got, seen)
					}
				}
				setLevel(t, s, ctx, p.LevelFull)
				again, err := d.PrepareDispatch(ctx, work, fresh, cp)
				sqltest.Require(t, err)
				if again.Result != p.Deny {
					t.Fatal("replayed decided key", again)
				}
			})
		}
	}
}

func TestAutoRefusalIsDataOnly(t *testing.T) {
	for _, outcome := range []p.Result{p.Allow, p.Deny, p.AskUser} {
		t.Run(string(outcome), func(t *testing.T) {
			s, ctx, work := levelWork(t, w.Submission{})
			a, cp := levelAction(t, work, "write")
			_, err := s.Pool.ExecContext(ctx, `INSERT INTO approvals
				(approval_id,session_id,work_id,action_key,action_sha256,action_name,origin,summary,category,scope_id,status,decision,expires_at)
				VALUES('old',?,?,'0:old',lower(hex(zeroblob(32))),?,?,'ignored','connectors',?,'denied','deny',utc_now())`, work.SessionID, work.ID, a.Name, a.Origin, a.ScopeID)
			sqltest.Require(t, err)
			other := a
			other.ScopeID = p.SiteID("other-account")
			f, prior, err := s.ReadDispatchFacts(ctx, work, other)
			sqltest.Require(t, err)
			if prior || f.PreviouslyDenied {
				t.Fatal("refusal crossed accounts")
			}
			cfg := security.DefaultSecurityConfig().Approval
			cfg.Model.Enabled = true
			calls := 0
			d := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{User: func(_ context.Context, in p.UserReview) (p.Result, error) {
				calls++
				if !in.PreviouslyDenied {
					t.Fatal("missing host refusal")
				}
				return outcome, nil
			}}, cfg)
			got, err := d.PrepareDispatch(ctx, work, a, cp)
			sqltest.Require(t, err)
			if got.Result != outcome || calls != 1 {
				t.Fatal(got, calls)
			}
			if outcome == p.Deny {
				setLevel(t, s, ctx, p.LevelFull)
				got, err = d.PrepareDispatch(ctx, work, a, cp)
				sqltest.Require(t, err)
				if got.Result != p.Deny || calls != 1 {
					t.Fatal("model denial replayed", got, calls)
				}
			}
		})
	}
}

func TestLevelUnattendedOverrides(t *testing.T) {
	for _, sub := range []w.Submission{{Scheduled: true}, {BackgroundSilent: true}} {
		s, ctx, work := levelWork(t, sub)
		d := approval.NewDispatcherWithReviewer(s, func(context.Context, p.WebsiteReview) (p.Result, error) {
			t.Fatal("unattended restriction sent for review")
			return p.Allow, nil
		})
		d.SetBuiltinConnectorCheck(func(string) bool { return true })
		for _, level := range []p.Level{p.LevelAsk, p.LevelAuto, p.LevelFull} {
			rev := setLevel(t, s, ctx, level)
			for _, rule := range []string{p.Ask, p.Deny, p.AskAlways} {
				website, cp := levelAction(t, work, "web")
				website.Key = string(level) + ":" + rule
				mode, siteDefault := rule, p.AskNewSites
				if rule == p.AskAlways {
					mode, siteDefault = p.Allow, p.AskAlways
				}
				_, err := s.Pool.ExecContext(ctx, `INSERT INTO permission_sites(origin,site_id,mode) VALUES(?,?,?) ON CONFLICT(origin) DO UPDATE SET mode=excluded.mode`, website.Origin, p.SiteID(website.Origin), mode)
				sqltest.Require(t, err)
				connDefault := p.AskSensitive
				if rule == p.AskAlways {
					connDefault = p.AskAlways
				}
				sqltest.Require(t, s.SetPermissionDefaults(ctx, p.DefaultsChange{Revision: rev, Websites: siteDefault, Connectors: connDefault}))
				rev++
				got, err := d.PrepareDispatch(ctx, work, website, cp)
				sqltest.Require(t, err)
				if got.Result != p.Deny {
					t.Fatal("unattended website", level, rule, got)
				}
				read, cp := levelAction(t, work, "read")
				read.ConnectorMode, read.BackgroundConnectorRead = mode, true
				got, err = d.PrepareDispatch(ctx, work, read, cp)
				sqltest.Require(t, err)
				if got.Result != p.Deny {
					t.Fatal("unattended connector", level, rule, got)
				}
			}
		}
	}
}
