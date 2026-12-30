package permissions_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/dearsprout/sprout/internal/capabilities/skill"
	alarms "github.com/dearsprout/sprout/internal/features/alarms/contract"
	roledata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/features/tool/dispatch"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	security "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func calendarOverride(t *testing.T, s *sqlite.Store, ctx context.Context, write bool, override string) (*tools.Registry, rttool.Call) {
	t.Helper()
	const phone = "a0b1c2d3-e4f5-4678-9012-abcdef123456"
	c, err := connector.New()
	sqltest.Require(t, err)
	c, err = c.WithBuiltins(s, t.TempDir(), nil, nil, nil)
	sqltest.Require(t, err)
	_, err = s.RegisterIOSInstallation(ctx, phone, [32]byte{}, alarms.Authorized)
	sqltest.Require(t, err)
	_, err = c.PutDeviceCapability(ctx, cc.DeviceCapability{Installation: phone, Capability: "calendar", Authorization: "authorized", Enabled: true})
	sqltest.Require(t, err)
	method, args := "calendar.read", `{"connector_id":"apple_calendar","command":"list_events","arguments":{"start":"2026-12-10","end":"2026-12-30"}}`
	if write {
		method, args = "calendar.manage", `{"connector_id":"apple_calendar","command":"delete_event","arguments":{"eventId":"abc","span":"future"}}`
		_, err = c.PollDevice(ctx, phone, 0)
	} else {
		_, err = c.PutDeviceSnapshot(ctx, phone, "calendar", json.RawMessage(`{"generatedAt":"2026-12-21T01:00:00Z","rangeStart":"2026-12-10","rangeEnd":"2027-02-19","calendars":[],"events":[]}`))
	}
	sqltest.Require(t, err)
	tree, err := c.MethodPermissions(ctx, "apple_calendar")
	sqltest.Require(t, err)
	_, err = c.SetMethodPermission(ctx, "apple_calendar", cc.MethodPermissionChange{Revision: tree.Revision, MethodID: method, Mode: override})
	sqltest.Require(t, err)
	return tools.New(s, nil, nil, nil, nil, c), rttool.Call{ToolCall: llm.ToolCall{ID: "calendar", Name: "connector.invoke", Arguments: args}, Step: 1}
}

func TestConnectorOverrideLevels(t *testing.T) {
	for _, method := range []string{"read", "write"} {
		for _, override := range []string{p.Allow, p.Ask, p.Deny} {
			for _, level := range []p.Level{p.LevelAsk, p.LevelAuto, p.LevelFull} {
				t.Run(method+"/"+override+"/"+string(level), func(t *testing.T) {
					s, ctx, work := levelWork(t, w.Submission{})
					setLevel(t, s, ctx, level)
					reg, c := calendarOverride(t, s, ctx, method == "write", override)
					a, needs, err := reg.ApprovalFor(ctx, work, c.Step, c)
					sqltest.Require(t, err)
					expected := override
					if level != p.LevelAsk && override != p.Allow {
						expected = p.Allow
						if method == "write" {
							expected = p.Ask
						}
					}
					if !needs || a.ConnectorMode != expected {
						t.Fatal(a.ConnectorMode, expected)
					}
					cfg := security.DefaultSecurityConfig().Approval
					cfg.Model.Enabled = true
					calls := 0
					d := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{User: func(context.Context, p.UserReview) (p.Result, error) {
						calls++
						return p.Allow, nil
					}}, cfg)
					a.Arguments = c.Arguments
					cp := agent.Checkpoint{Version: 1, PendingStep: c.Step, Pending: []llm.ToolCall{c.ToolCall}, InFlight: &agent.InFlightCall{ID: c.ID}}
					got, err := d.PrepareDispatch(ctx, work, a, cp)
					sqltest.Require(t, err)
					want := p.Result(p.Allow)
					if expected == p.Deny {
						want = p.Deny
					} else if expected == p.Ask && level == p.LevelAsk {
						want = p.AskUser
					}
					if got.Result != want || got.FullApproved != (expected == p.Ask && level == p.LevelFull) || (calls == 1) != (expected == p.Ask && level == p.LevelAuto) || calls > 1 {
						t.Fatal(got, calls)
					}
					if method == "read" && got.Result == p.Allow {
						if result := sqltest.InvokeAuthorized(reg, ctx, work, c, a); result.Outcome != toolresult.ToolCompleted {
							t.Fatal(result.Content)
						}
						again, err := d.PrepareDispatch(ctx, work, a, cp)
						sqltest.Require(t, err)
						if again.Result != p.Deny || again.Reason != "consumed" {
							t.Fatal(again)
						}
					}
				})
			}
		}
	}
}

func TestConnectorRebindBeforeDispatch(t *testing.T) {
	for _, level := range []p.Level{p.LevelAuto, p.LevelFull} {
		t.Run(string(level), func(t *testing.T) {
			s, ctx, work := levelWork(t, w.Submission{})
			setLevel(t, s, ctx, level)
			reg, c := calendarOverride(t, s, ctx, true, p.Deny)
			cfg := security.DefaultSecurityConfig().Approval
			cfg.Model.Enabled = true
			store := &levelSwitchStore{Store: s}
			change := func() { setLevel(t, s, ctx, p.LevelAsk) }
			if level == p.LevelFull {
				store.change = change
			}
			reviews := 0
			d := approval.NewConfiguredDispatcher(store, p.ApprovalReviewers{User: func(context.Context, p.UserReview) (p.Result, error) {
				reviews++
				change()
				return p.Allow, nil
			}}, cfg)
			role := &roledata.Role{Work: work, Store: s, Registry: reg, Skills: &skill.Catalog{}, Authorizer: d, Lease: time.Minute,
				Allowed: func(context.Context, rttool.Call) bool { return true }, Agent: agent.Agent{Tools: []string{"*"}}}
			sqltest.Require(t, dispatch.DeclareTools(ctx, role, false))
			ctx = agent.WithSnapshot(ctx, agent.Snapshot{Cursor: agent.Checkpoint{Version: 1, PendingStep: c.Step, Pending: []llm.ToolCall{c.ToolCall}}})
			for _, h := range role.Agent.Hooks {
				if h.Event != hook.PreToolUse || h.Match != c.Name {
					continue
				}
				out, err := h.Handler(ctx, hook.Payload{Tool: c.Name, Step: c.Step, CallID: c.ID, Arguments: json.RawMessage(c.Arguments)})
				sqltest.Require(t, err)
				if out.Verdict != hook.Deny || (reviews == 1) != (level == p.LevelAuto) || reviews > 1 {
					t.Fatal(out, reviews)
				}
				return
			}
			t.Fatal("missing connector hook")
		})
	}
}

func TestConnectorPolicyAtLaunch(t *testing.T) {
	s, ctx, work := levelWork(t, w.Submission{})
	setLevel(t, s, ctx, p.LevelFull)
	reg, c := calendarOverride(t, s, ctx, false, p.Deny)
	a, _, err := reg.ApprovalFor(ctx, work, c.Step, c)
	sqltest.Require(t, err)
	a.Arguments = c.Arguments
	cp := agent.Checkpoint{Version: 1, PendingStep: c.Step, Pending: []llm.ToolCall{c.ToolCall}, InFlight: &agent.InFlightCall{ID: c.ID}}
	auth, err := approval.NewDispatcher(s).PrepareDispatch(ctx, work, a, cp)
	sqltest.Require(t, err)
	if auth.Result != p.Allow {
		t.Fatal(auth)
	}
	for _, level := range []p.Level{p.LevelAsk, p.LevelFull} {
		setLevel(t, s, ctx, level)
		if result := sqltest.InvokeAuthorized(reg, ctx, work, c, a); result.Outcome == toolresult.ToolCompleted {
			t.Fatal("stale connector authority", level)
		}
	}
}
