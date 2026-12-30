package approval

import (
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	security "github.com/dearsprout/sprout/internal/security/review"
	"strings"

	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"testing"
	"time"
)

type dispatchFixture struct {
	called int
	facts  p.Facts
	prior  bool
}

func (s *dispatchFixture) ReadDispatchFacts(context.Context, workdata.Work, p.Action) (p.Facts, bool, error) {
	return s.facts, s.prior, nil
}

func (s *dispatchFixture) PrepareAuthorizedAction(_ context.Context, _ workdata.Work, a p.Action, _ json.RawMessage, e p.Evaluator) (p.Authorization, error) {
	s.called++
	return p.Authorization{Result: e(s.facts, a)}, nil
}
func (s *dispatchFixture) ReadNavigationAuthority(context.Context, string, string, string, string) (p.Facts, bool, error) {
	return s.facts, true, nil
}
func TestSamePolicyControlsDispatchAndNavigation(t *testing.T) {
	s := &dispatchFixture{facts: p.Facts{SiteRule: p.Allow}}
	d := NewDispatcherWithPolicy(s, func(p.Facts, p.Action) p.Result { return p.Deny })
	w := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
	a := p.Action{Key: "call", WindowID: "window", Origin: "https://example.org", Name: "browser.manage_windows"}
	v, err := d.PrepareDispatch(t.Context(), w, a, nil)
	if err != nil || v.Result != p.Deny || s.called != 1 {
		t.Fatal(v, err)
	}
	if allowed, _ := d.BrowserNavigationAllowed(t.Context(), "s", "w", "window", a.Origin); allowed {
		t.Fatal("navigation bypassed configured policy")
	}
}
func TestInvalidHostContextCannotReachStorage(t *testing.T) {
	s := &dispatchFixture{}
	d := NewDispatcher(s)
	if _, err := d.PrepareDispatch(t.Context(), workdata.Work{}, p.Action{Key: "call"}, nil); err == nil || s.called != 0 {
		t.Fatal("invalid context accepted", err)
	}
}

func TestWebsiteAskRulesAndAutoReviewFallback(t *testing.T) {
	for _, tc := range []struct {
		name, rule       string
		sensitive, prior bool
		model            p.Result
		err              error
		want             p.Result
		calls            int
	}{
		{"always allow", p.Allow, false, false, p.Deny, nil, p.Allow, 0},
		{"always deny", p.Deny, false, false, p.Allow, nil, p.Deny, 0},
		{"always ask", p.Ask, false, false, p.Allow, nil, p.AskUser, 0},
		{"sensitive", p.Allow, true, false, p.Allow, nil, p.AskUser, 0},
		{"pending", "", false, true, p.Allow, nil, p.AskUser, 0},
		{"model allow", "", false, false, p.Allow, nil, p.Allow, 1},
		{"model deny", "", false, false, p.Deny, nil, p.Deny, 1},
		{"model asks", "", false, false, p.AskUser, nil, p.AskUser, 1},
		{"timeout", "", false, false, p.Deny, context.DeadlineExceeded, p.AskUser, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			level := p.LevelAuto
			if tc.rule == p.Ask || tc.rule == p.Deny {
				level = p.LevelAsk
			}
			s := &dispatchFixture{facts: p.Facts{SiteRule: tc.rule, Defaults: p.Defaults{Level: level}}, prior: tc.prior}
			calls := 0
			d := NewDispatcherWithReviewer(s, func(context.Context, p.WebsiteReview) (p.Result, error) { calls++; return tc.model, tc.err })
			w := workdata.Work{Submission: workdata.Submission{Kind: "chat", Text: "read public news"}}
			a := p.Action{Key: "call", WindowID: "window", Origin: "https://example.org", Name: "browser.manage_windows", Navigation: true, Sensitive: tc.sensitive, UserNamedSite: true}
			got, err := d.PrepareDispatch(t.Context(), w, a, nil)
			if err != nil || got.Result != tc.want || calls != tc.calls {
				t.Fatal(got, err, calls)
			}
		})
	}
}

func TestSwitchToAskRestoresSiteDenyDuringReview(t *testing.T) {
	s := &dispatchFixture{facts: p.Facts{Defaults: p.Defaults{Level: p.LevelAuto}, SiteRule: p.Deny}}
	d := NewDispatcherWithReviewer(s, func(context.Context, p.WebsiteReview) (p.Result, error) {
		s.facts.Defaults.Level = p.LevelAsk
		return p.Allow, nil
	})
	got, err := d.PrepareDispatch(t.Context(), workdata.Work{Submission: workdata.Submission{Kind: "chat"}}, p.Action{Key: "call", WindowID: "window", Origin: "https://example.org", Navigation: true}, nil)
	if err != nil || got.Result != p.Deny {
		t.Fatal(got, err)
	}
}

func TestCancelledWorkDoesNotCreateHumanApproval(t *testing.T) {
	s := &dispatchFixture{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := NewDispatcherWithReviewer(s, func(context.Context, p.WebsiteReview) (p.Result, error) {
		cancel()
		return p.AskUser, context.DeadlineExceeded
	})
	_, err := d.PrepareDispatch(ctx, workdata.Work{Submission: workdata.Submission{Kind: "chat"}}, p.Action{Key: "call", WindowID: "window", Origin: "https://example.org", Navigation: true}, nil)
	if err != context.Canceled || s.called != 0 {
		t.Fatal(err, s.called)
	}
}

func TestDOMReviewDoesNotInheritSiteGrant(t *testing.T) {
	for _, tc := range []struct {
		name, rule         string
		enabled, sensitive bool
		model, want        p.Result
		calls              int
	}{
		{"allowed site still reviews unknown control", p.Allow, true, false, p.Allow, p.Allow, 1},
		{"unknown stays human when model off", p.Allow, false, false, p.Allow, p.AskUser, 0},
		{"explicit deny", p.Deny, true, false, p.Allow, p.Deny, 0},
		{"explicit ask", p.Ask, true, false, p.Allow, p.AskUser, 0},
		{"sensitive never model", p.Allow, true, true, p.Allow, p.AskUser, 0},
		{"uncertain", p.Allow, true, false, p.AskUser, p.AskUser, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &dispatchFixture{facts: p.Facts{SiteRule: tc.rule, WindowGrant: true, TaskGrant: true}}
			calls := 0
			var reviewer p.WebsiteReviewer
			if tc.enabled {
				reviewer = func(_ context.Context, v p.WebsiteReview) (p.Result, error) {
					calls++
					if v.Context == nil || v.Context.PageTitle != "News" {
						t.Fatal("lost host context", v)
					}
					return tc.model, nil
				}
			}
			d := NewDispatcherWithReviewer(store, reviewer)
			got, err := d.PrepareDispatch(t.Context(), workdata.Work{Submission: workdata.Submission{Kind: "chat"}}, p.Action{Key: "k", WindowID: "w", Origin: "https://example.com", ReviewRequired: true, Sensitive: tc.sensitive, ReviewContext: &p.WebsiteContext{PageTitle: "News"}}, nil)
			if err != nil || got.Result != tc.want || calls != tc.calls {
				t.Fatal(got, err, calls)
			}
		})
	}
}

func TestWebsiteReviewUsesHostPublicPurpose(t *testing.T) {
	s := &dispatchFixture{}
	d := NewDispatcherWithReviewer(s, func(_ context.Context, in p.WebsiteReview) (p.Result, error) {
		if in.UserRequest != `{"task":"public science","mode":"public_read_only_research"}` {
			t.Fatal(in.UserRequest)
		}
		return p.Allow, nil
	})
	w := workdata.Work{Submission: workdata.Submission{Kind: "subagent", DelegationRole: workdata.DelegationBrowser, BackgroundSilent: true, Text: "Long internal reporter instructions", ApprovalPurpose: `{"task":"public science","mode":"public_read_only_research"}`}}
	got, err := d.PrepareDispatch(t.Context(), w, p.Action{Key: "call", WindowID: "window", Origin: "https://example.org", Name: "browser.manage_windows", Navigation: true}, nil)
	if err != nil || got.Result != p.Allow {
		t.Fatal(got, err)
	}
}

type liveFixture struct{ dispatchFixture }

func (*liveFixture) ActiveVoiceCall(context.Context, workdata.Work) (string, error) {
	return "call", nil
}

func TestVoiceConnectorScopeAndScheduledWork(t *testing.T) {
	for _, tc := range []struct {
		mode   string
		screen bool
		want   p.Result
	}{
		{p.Allow, false, p.Allow}, {p.Deny, false, p.Deny}, {p.Ask, false, p.AskUser},
		{p.Allow, true, p.AskUser}, {p.Ask, true, p.AskUser}, {p.Deny, true, p.Deny},
	} {
		store := &liveFixture{}
		w := workdata.Work{Submission: workdata.Submission{Kind: "chat", DeviceBinding: workdata.DeviceBinding{VoiceCallID: "call"}}}
		a := p.Action{Category: p.Connectors, Origin: "calendar", Key: "1:call", ScopeID: p.SiteID("calendar"), Name: "connector.invoke", ConnectorMode: tc.mode, ScreenOnly: tc.screen}
		auth, err := NewDispatcher(store).PrepareDispatch(t.Context(), w, a, nil)
		if err != nil || auth.Result != tc.want {
			t.Fatal(tc, auth, err)
		}
	}
	w := workdata.Work{Submission: workdata.Submission{Kind: "chat", Scheduled: true, DeviceBinding: workdata.DeviceBinding{VoiceCallID: "call"}}}
	store := &liveFixture{}
	d := NewDispatcherWithReviewer(store, func(_ context.Context, in p.WebsiteReview) (p.Result, error) {
		if !in.Unattended {
			t.Fatal("scheduled review must be unattended")
		}
		return p.Deny, nil
	})
	for _, a := range []p.Action{
		{Category: p.Exec, Key: "1:exec", Name: "process.exec", Origin: "local", Sensitive: true, ScopeID: "exec", ExecReview: p.ExecReview{Scope: "workspace", Automatic: true}},
		{Category: p.Websites, Key: "1:web", Name: "browser.manage_windows", Origin: "https://example.org", WindowID: "w", Navigation: true},
	} {
		got, err := d.PrepareDispatch(t.Context(), w, a, nil)
		if got.Result != p.Deny || (err != nil) != (a.Category == p.Exec) {
			t.Fatal(got, err)
		}
	}
	if store.called != 1 {
		t.Fatal("scheduled authority")
	}

}

type externalFacts struct{ dispatchFixture }

func (*externalFacts) ReadVoiceEvidence(context.Context, workdata.Work, p.Action, string) (p.VoiceEvidence, error) {
	return p.VoiceEvidence{}, nil
}
func (*externalFacts) ReadConversation(context.Context, workdata.Work, bool) (p.ConversationSnapshot, error) {
	return p.ConversationSnapshot{Turns: []p.Turn{{Text: "test"}}}, nil
}

func TestReviewDeadlinesAndFailureFallback(t *testing.T) {
	cfg := security.DefaultSecurityConfig().Approval
	cfg.Model.Enabled = true
	if cfg.Model.InferenceTimeout != 15*time.Second || cfg.Voice.InferenceTimeout != 5*time.Second {
		t.Fatal("local or voice inference timeout changed")
	}
	for _, runtime := range []string{"", "builtin", "remote"} {
		ctx := agent.WithSnapshot(t.Context(), agent.Snapshot{Cursor: agent.Checkpoint{Runtime: runtime}})
		check := func(limited context.Context, want time.Duration) {
			t.Helper()
			deadline, ok := limited.Deadline()
			if left := time.Until(deadline); !ok || left > want || left < want-time.Second {
				t.Fatalf("runtime %q remaining %v, want %v", runtime, left, want)
			}
		}
		want := 17 * time.Second
		if runtime == "remote" {
			want = 30 * time.Second
		}
		calls := 0
		review := func(ctx context.Context) (p.Result, error) {
			check(ctx, want)
			calls++
			return p.Allow, context.DeadlineExceeded
		}
		store := &externalFacts{}
		store.facts.Defaults.Level = p.LevelAuto
		d := NewConfiguredDispatcher(store, p.ApprovalReviewers{
			User:    func(ctx context.Context, _ p.UserReview) (p.Result, error) { return review(ctx) },
			Website: func(ctx context.Context, _ p.WebsiteReview) (p.Result, error) { return review(ctx) },
		}, cfg)
		w := workdata.Work{Submission: workdata.Submission{Kind: "chat", Text: "task"}}
		for _, a := range []p.Action{
			{Key: "user", Name: "connector.invoke", Category: p.Connectors, ConnectorMode: p.Ask, ScopeID: strings.Repeat("a", 32), Origin: "test", Operation: "test"},
			{Key: "site", WindowID: "window", Origin: "https://example.org", Name: "browser.manage_windows", Navigation: true},
		} {
			got, err := d.PrepareDispatch(ctx, w, a, nil)
			if err != nil || got.Result != p.AskUser {
				t.Fatal("review timeout bypassed fallback", a.Key, got, err)
			}
		}
		if calls != 2 {
			t.Fatal("missing user or website review", calls)
		}
		voice, stop := reviewDeadline(ctx, cfg.Voice.ReviewConfig, true)
		check(voice, 7*time.Second)
		stop()
		parent, cancel := context.WithTimeout(ctx, 4*time.Second)
		limited, stop := reviewDeadline(parent, cfg.Model.ReviewConfig, false)
		check(limited, 3*time.Second)
		stop()
		cancel()
	}
}

func TestExternalAuthorityBoundaries(t *testing.T) {
	ctx := agent.WithSnapshot(t.Context(), agent.Snapshot{Cursor: agent.Checkpoint{Runtime: "outside", Model: "m"}})
	s := &externalFacts{}
	cfg := security.DefaultSecurityConfig().Approval
	cfg.Model.Enabled = true
	calls := 0
	d := NewConfiguredDispatcher(s, p.ApprovalReviewers{User: func(context.Context, p.UserReview) (p.Result, error) { calls++; return p.Allow, nil }}, cfg)
	w := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
	for _, op := range []string{"payment", "password", "change_account", "normal"} {
		a := p.Action{Key: "k", Name: "connector.invoke", Category: p.Connectors, ConnectorMode: p.Ask, ScopeID: strings.Repeat("a", 32), Origin: "test", ScreenOnly: p.RequiresScreen(op), Operation: op}
		got, err := d.PrepareDispatch(ctx, w, a, nil)
		if err != nil || op != "normal" && (got.Result != p.AskUser || calls != 0) || op == "normal" && (got.Result != p.Allow || calls != 1) {
			t.Fatal(op, got, err, calls)
		}
	}
	for _, sub := range []workdata.Submission{{Kind: "chat", BackgroundSilent: true}, {Kind: "chat", Scheduled: true}, {Kind: "subagent"}} {
		a := p.Action{Key: "k", Name: "process.exec", Category: p.Exec, ScopeID: "exec", Origin: "local", Sensitive: true}
		got, err := d.PrepareDispatch(ctx, workdata.Work{Submission: sub}, a, nil)
		if err == nil || got.Result != p.Deny || calls != 1 || s.called != 4 {
			t.Fatal(got, err, calls, s.called)
		}
	}
}
