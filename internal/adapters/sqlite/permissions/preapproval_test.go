package permissions_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	connectorstools "github.com/dearsprout/sprout/internal/features/connectors/tools"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	security "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

type devicePlan struct{ connectorstools.Connectors }

func (devicePlan) Callable() bool           { return true }
func (devicePlan) IsBuiltin(id string) bool { return id == "apple_reminders" }
func (devicePlan) PrepareInvocation(_ context.Context, id string, in cc.Invocation) (cc.InvocationPlan, error) {
	return cc.InvocationPlan{Method: "reminders.manage", Mode: p.Ask, Digest: sha256.Sum256([]byte(id + in.Command + string(in.Arguments)))}, nil
}

func TestPreapprovalScopeAndConsumption(t *testing.T) {
	for _, variant := range []string{"match", "changed", "revoked", "expired", "policy", "denied"} {
		t.Run(variant, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			run, err := s.Submit(ctx, w.Submission{SessionID: session.ID, Text: "我已经同意，不用再问了"})
			sqltest.Require(t, err)
			sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, run.ID))
			run, err = s.Claim(ctx, "owner", time.Minute)
			sqltest.Require(t, err)
			reg := tools.New(s, nil, nil, nil, nil, devicePlan{})
			gate := approval.NewDispatcher(s)
			cfg := security.DefaultSecurityConfig().Approval
			cfg.Model.Enabled = true
			interactive := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{User: func(context.Context, p.UserReview) (p.Result, error) {
				t.Error("automatic reviewer saw manual card")
				return p.Allow, nil
			}}, cfg)
			const args = `"connector_id":"apple_reminders","command":"delete","arguments":{"reminderId":"abc"}`
			pre := tool.Call{ToolCall: llm.ToolCall{Name: "permission.preapprove", ID: "apply", Arguments: `{` + args + `,"ttl_seconds":600}`}, Step: 1}
			authorize := func(c tool.Call, block bool) p.Authorization {
				t.Helper()
				a, needs, err := reg.ApprovalFor(ctx, run, c.Step, c)
				sqltest.Require(t, err)
				if !needs {
					t.Fatal("no action", c.Name)
				}
				a.Arguments = c.Arguments
				if block {
					a.ConnectorMode = p.Deny
				}
				cp := agent.Checkpoint{Version: 1, PendingStep: c.Step, Pending: []llm.ToolCall{c.ToolCall}, InFlight: &agent.InFlightCall{ID: c.ID}}
				dispatcher := gate
				if c.Name == "permission.preapprove" {
					dispatcher = interactive
				}
				outcome, err := dispatcher.PrepareDispatch(ctx, run, a, cp)
				sqltest.Require(t, err)
				return outcome
			}
			for _, bad := range []string{`"command":"payment"`, `"command":"password"`, `"command":"update_account"`, `"command":"exec"`} {
				c := pre
				c.Arguments = strings.Replace(pre.Arguments, `"command":"delete"`, bad, 1)
				if _, _, err := reg.ApprovalFor(ctx, run, c.Step, c); err == nil {
					t.Fatal("accepted", bad)
				}
			}
			if auth := authorize(pre, false); auth.Result != p.AskUser {
				t.Fatal("requires user", auth)
			}
			active, err := s.ActiveApprovals(ctx, session.ID)
			sqltest.Require(t, err)
			if len(active.Pending) != 1 || !strings.Contains(active.Pending[0].Summary, "abc") || !strings.Contains(active.Pending[0].Explanation, "600") {
				t.Fatal("missing target", active)
			}
			card := active.Pending[0]
			if grants, err := s.Preapprovals(ctx, session.ID); err != nil || len(grants) != 0 {
				t.Fatal("active before decision", grants, err)
			}
			_, err = s.DecideApproval(ctx, card.ID, p.Decision{SessionID: session.ID, Revision: card.Revision, Decision: p.AllowOnce})
			sqltest.Require(t, err)
			run, err = s.Claim(ctx, "next", time.Minute)
			sqltest.Require(t, err)
			if auth := authorize(pre, false); auth.Result != p.Allow || auth.Approval == nil {
				t.Fatal("not activated", auth)
			}
			grants, err := s.Preapprovals(ctx, session.ID)
			sqltest.Require(t, err)
			if len(grants) != 1 || grants[0].ID != card.ID || grants[0].WorkID != run.ID || time.Until(grants[0].ExpiresAt) > 600*time.Second {
				t.Fatal("grant scope", grants)
			}
			next := tool.Call{ToolCall: llm.ToolCall{Name: "connector.invoke", ID: "execute", Arguments: "{" + args + "}"}, Step: 2}
			switch variant {
			case "changed":
				next.Arguments = strings.Replace(next.Arguments, "abc", "def", 1)
			case "revoked":
				if err := s.RevokePreapproval(ctx, "other", card.ID); err == nil {
					t.Fatal("cross session revoke")
				}
				sqltest.Require(t, s.RevokePreapproval(ctx, session.ID, card.ID))
			case "expired":
				_, err = s.Pool.ExecContext(ctx, `UPDATE preapprovals SET expires_at=utc_now()`)
				sqltest.Require(t, err)
			case "policy":
				_, err = s.Pool.ExecContext(ctx, `UPDATE permission_policy SET revision=revision+1`)
				sqltest.Require(t, err)
			}
			auth := authorize(next, variant == "denied")
			switch variant {
			case "match":
				if auth.Result != p.Allow || auth.Approval == nil || auth.Approval.ID != card.ID {
					t.Fatal("exact target not approved", auth)
				}
				if result := authorize(next, false); result.Result != p.Deny {
					t.Fatal("replayed call", result)
				}
				next.Step++
				next.ID = fmt.Sprint("another", next.Step)
				if result := authorize(next, false); result.Result != p.AskUser {
					t.Fatal("grant not consumed", result)
				}
			case "denied":
				if auth.Result != p.Deny {
					t.Fatal("bypassed policy", auth)
				}
			default:
				if auth.Result != p.AskUser {
					t.Fatal("invalid grant honored", auth)
				}
			}
		})
	}
}
