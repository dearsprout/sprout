package settings

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	localhttps "github.com/dearsprout/sprout/internal/bootstrap/https"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	modelsettings "github.com/dearsprout/sprout/internal/features/modelsettings"
	setup "github.com/dearsprout/sprout/internal/features/setup/contract"
	setuptools "github.com/dearsprout/sprout/internal/features/setup/tools"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	security "github.com/dearsprout/sprout/internal/security/review"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

func TestHTTPSSetupApproval(t *testing.T) {
	const raw = `version: 1
settings: {listen: "127.0.0.1:8780"} # keep
external_access:
  public_origin: https://sprout.example.org
  trusted_proxies: ["192.168.1.4"]
`
	for _, decision := range []string{p.AllowOnce, p.Deny, "full", "auto"} {
		t.Run(decision, func(t *testing.T) {
			live, _, path := testModelSettings(t, raw)
			h, err := localhttps.Open(filepath.Dir(path), "127.0.0.1:8780", false)
			sqltest.Require(t, err)
			h.Attach(live.SaveHTTPS)
			db, ctx := sqltest.Database(t)
			fixture := &installFixture{}
			reg := tools.New(db, nil, nil, nil, nil, nil, tools.WithSetup(&setuptools.Service{Store: db, Models: modelsettings.New(fixture, nil, nil, nil), Programs: fixture, HTTPS: h}))
			session, err := db.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			_, err = db.Submit(ctx, w.Submission{Kind: "chat", SessionID: session.ID, Text: "开启本机 HTTPS"})
			sqltest.Require(t, err)
			work, err := db.Claim(ctx, "fixture", time.Minute)
			sqltest.Require(t, err)
			c := tool.Call{ToolCall: llm.ToolCall{ID: "enable", Name: "setup.set_https", Arguments: `{"enabled":true}`}, Step: 1}
			for _, args := range []string{`{}`, `{"enabled":null}`, `{"enabled":"false"}`, `{"enabled":true,"listen":"127.0.0.1:1"}`} {
				invalid := c
				invalid.Arguments = args
				if _, ok, e := reg.ApprovalFor(ctx, work, 1, invalid); ok && e == nil {
					t.Fatal("invalid arguments accepted", args)
				}
			}
			a, ok, err := reg.ApprovalFor(ctx, work, 1, c)
			if err != nil || !ok || !a.Setup() || a.ScreenOnly || !strings.Contains(a.CardTitle, "开启") {
				t.Fatal("wrong approval", err)
			}
			a.Arguments = c.Arguments
			sqltest.InvokeAuthorized(reg, ctx, work, c, a)
			if h.HTTPSStatus().Enabled {
				t.Fatal("missing receipt accepted")
			}
			current, err := db.PermissionSnapshot(ctx)
			sqltest.Require(t, err)
			level := p.LevelAsk
			if decision == "full" {
				level = p.LevelFull
			} else if decision == "auto" {
				level = p.LevelAuto
			}
			sqltest.Require(t, db.SetPermissionDefaults(ctx, p.DefaultsChange{Revision: current.Revision, Level: level}))
			config := security.DefaultSecurityConfig().Approval
			config.Model.Enabled = true
			calls := 0
			gate := approval.NewConfiguredDispatcher(db, p.ApprovalReviewers{User: func(context.Context, p.UserReview) (p.Result, error) { calls++; return p.Allow, nil }}, config)
			cp := agent.Checkpoint{Version: 1, PendingStep: 1, Pending: []llm.ToolCall{c.ToolCall}, InFlight: &agent.InFlightCall{ID: c.ID}}
			auth, err := gate.PrepareDispatch(ctx, work, a, cp)
			sqltest.Require(t, err)
			if (decision == "auto") != (calls == 1 && auth.ModelReviewID != "") || calls > 1 {
				t.Fatal("wrong review path", calls)
			}
			if level == p.LevelAsk {
				list, err := db.ActiveApprovals(ctx, work.SessionID)
				sqltest.Require(t, err)
				if auth.Result != p.AskUser || len(list.Pending) != 1 || list.Pending[0].Title != a.CardTitle {
					t.Fatal("missing approval card", auth, list)
				}
				card := list.Pending[0]
				var storedName, storedScope string
				sqltest.Require(t, db.Pool.QueryRowContext(ctx, "SELECT action_name,scope_id FROM approvals WHERE approval_id=?", card.ID).Scan(&storedName, &storedScope))
				if storedName != c.Name || storedScope != a.ScopeID {
					t.Fatal("unexpected HTTPS approval binding", storedName, storedScope)
				}
				_, err = db.DecideApproval(ctx, card.ID, p.Decision{SessionID: session.ID, Revision: card.Revision, Decision: decision})
				sqltest.Require(t, err)
				work, err = db.Claim(ctx, "resume", time.Minute)
				sqltest.Require(t, err)
				auth, err = gate.PrepareDispatch(ctx, work, a, cp)
				sqltest.Require(t, err)
				if decision == p.Deny {
					b, err := os.ReadFile(path)
					if err != nil || auth.Result != p.Deny || string(b) != raw || h.HTTPSStatus().Enabled {
						t.Fatal("denied operation changed settings")
					}
					return
				}
				if auth.Approval == nil || auth.Approval.Action != c.Name {
					t.Fatal("incorrect receipt")
				}
			}
			if auth.Result != p.Allow {
				t.Fatal("not authorized", auth)
			}
			a.Approval, a.FullApproved, a.ModelReviewID = auth.Approval, auth.FullApproved, auth.ModelReviewID
			changed := c
			changed.Arguments = `{"enabled":false}`
			sqltest.InvokeAuthorized(reg, ctx, work, changed, a)
			if b, err := os.ReadFile(path); err != nil || string(b) != raw {
				t.Fatal("argument change accepted")
			}
			result := sqltest.InvokeAuthorized(reg, ctx, work, c, a)
			var status setup.HTTPSStatus
			if json.Unmarshal([]byte(result.Content), &status) != nil || !status.Enabled || status.CertificateURL != "http://127.0.0.1:8780"+setup.CertificatePath || status.Fingerprint != localhttps.Fingerprint(h.CertificateDER()) || strings.Contains(result.Content, "PRIVATE") {
				t.Fatal("incorrect setup result", result.Content)
			}
			b, err := os.ReadFile(path)
			sqltest.Require(t, err)
			if !strings.Contains(string(b), "https: true") || !strings.HasSuffix(string(b), raw[strings.Index(raw, "# keep"):]) || !strings.Contains(string(b), "127.0.0.1:8780") {
				t.Fatal("unrelated change")
			}
			var view struct {
				HTTPS setup.HTTPSStatus `json:"https"`
			}
			text := sqltest.Invoke(reg, ctx, work, tool.Call{ToolCall: llm.ToolCall{ID: "status", Name: "setup.get_status", Arguments: "{}"}, Step: 2})
			if json.Unmarshal([]byte(text), &view) != nil || view.HTTPS != h.HTTPSStatus() {
				t.Fatal("setup status mismatch")
			}
		})
	}
}
