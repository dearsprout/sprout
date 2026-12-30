package permissions_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/security/approval"
	security "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func TestChatAuthorizesExactActionOnce(t *testing.T) {
	for _, kind := range []string{"connector", "screen", "sensitive", "ordinary", "always", "deny"} {
		t.Run(kind, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			room, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			_, err = s.Submit(ctx, w.Submission{SessionID: room.ID, Text: "请发出通知"})
			sqltest.Require(t, err)
			work, err := s.Claim(ctx, "chat", time.Minute)
			sqltest.Require(t, err)
			a := p.Action{Key: "1:call", Category: p.Websites, WindowID: record.NewID(), Origin: "https://example.org", Name: "browser.act", Sensitive: true, Operation: "send notice", Digest: sha256.Sum256([]byte("bound arguments"))}
			switch kind {
			case "screen":
				a.ScreenOnly = true
			case "ordinary":
				a.Sensitive = false
			case "connector", "always", "deny":
				a.Category, a.Origin, a.Name, a.ScopeID, a.ConnectorMode, a.ExternalWrite = p.Connectors, "mail", "connector.invoke", p.SiteID("mail"), p.Ask, true
				if kind == "deny" {
					a.ConnectorMode = p.Deny
				}
				if kind == "always" {
					inv, err := s.PermissionInventory(ctx, p.Connectors)
					sqltest.Require(t, err)
					sqltest.Require(t, s.SetPermissionDefaults(ctx, p.DefaultsChange{Revision: inv.Revision, Connectors: p.AskAlways}))
				}
			}
			cfg := security.DefaultSecurityConfig().Approval
			cfg.Model.Enabled = true
			calls := 0
			validate := func(turns []p.Turn) {
				calls++
				if len(turns) != 1 || turns[0] != (p.Turn{Role: "user", Text: "请发出通知"}) {
					t.Fatal(turns)
				}
			}
			d := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{
				User: func(_ context.Context, in p.UserReview) (p.Result, error) {
					if kind == "ordinary" || in.Question != "" || in.QuestionInterrupted || in.Operation != a.Operation {
						t.Fatal(in)
					}
					validate(in.Conversation)
					return p.Allow, nil
				},
				Website: func(_ context.Context, in p.WebsiteReview) (p.Result, error) {
					if kind != "ordinary" {
						t.Fatal("unexpected site review")
					}
					validate(in.Conversation)
					return p.Allow, nil
				},
			}, cfg)
			cp := sqltest.Turn(json.RawMessage(`{"version":1,"toolInFlight":"call"}`))
			got, err := d.PrepareDispatch(ctx, work, a, cp)
			sqltest.Require(t, err)
			switch kind {
			case "screen":
				if got.Result != p.AskUser || calls != 0 {
					t.Fatal(got, calls)
				}
			case "deny":
				if got.Result != p.Deny || calls != 0 {
					t.Fatal(got, calls)
				}
			default:
				if got.Result != p.Allow || got.ModelReviewID == "" || calls != 1 {
					t.Fatal(got, calls)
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
