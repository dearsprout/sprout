package codex_test

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/agent/codex"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/features/identity"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	"github.com/dearsprout/sprout/internal/features/tool/dispatch"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

func TestExternalDiscoveryInstructions(t *testing.T) {
	const route = "tool.call"
	for _, external := range []bool{false, true} {
		text, err := prompt.FilterTools(promptdata.Block("discovery/instructions"), map[string]bool{discovery.LoadToolNamespace: true, route: external})
		sqltest.Require(t, err)
		for _, name := range []string{discovery.LoadToolNamespace, route} {
			wire := "mcp__sprout__" + strings.ReplaceAll(name, ".", "__")
			if strings.Contains(text, wire) != external || strings.Contains(text, strings.Replace(wire, "sprout__", "sprout.", 1)) != external {
				t.Fatal(wire, external)
			}
		}
		if strings.Contains(text, "list_mcp_resources") != external || strings.Contains(text, "call_mcp_tool") != external {
			t.Fatal("wrong discovery scope")
		}
	}
}

// Exercise a persistent chat with the production catalog. No handler other
// than discovery runs against the registry. All effects are synthetic.
func TestLiveAvatarDiscovery(t *testing.T) {
	if os.Getenv("SPROUT_CODEX_AVATAR_LIVE") != "1" {
		t.Skip("requires SPROUT_CODEX_AVATAR_LIVE=1")
	}
	c := syntheticChat(t)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	c.ctx = ctx
	c.driver = codex.Driver{Home: t.TempDir()}
	sqltest.Require(t, os.Chmod(c.driver.Home, 0700))
	c.model, c.dynamic = testModel, ""
	w := c.claim("帮我换个头像，想要一只橘色小猫。")
	r := tools.New(c.db, nil, nil, nil, nil, nil, tools.WithAvatarAssets(identity.NewAssets(t.TempDir())))
	c.base = r.NamespaceGuidance(ctx, w) + promptdata.Block("session/instruction") + "\n" + promptdata.Block("session/routing")
	var calls []string
	c.configure = func(a *agent.Agent) {
		a.Registry = rttool.NewRegistry()
		a.Authorize = []rttool.Authorizer{func(_ context.Context, action rttool.Action) (hook.Decision, error) {
			if action.Name == discovery.LoadToolNamespace || action.Name == "avatar.create" {
				return hook.Decision{Verdict: hook.Allow}, nil
			}
			return hook.Decision{Verdict: hook.Deny}, nil
		}}
		a.Budget.MaxToolCalls = 2
		a.Budget.MaxAttempts = 1
		for _, s := range r.Specs(ctx, w) {
			entry, _ := r.LookupEntry(s.Name)
			d := rttool.Definition{Tool: s, Version: "test", Discovery: s.Name == discovery.LoadToolNamespace}
			if !entry.Resident(true) {
				ns := entry.Namespace()
				d.DeferredNamespace = ns
				d.Advertise = func(ctx context.Context) bool { return discovery.Discovered(ns, agent.Current(ctx).Items) }
			}
			d.Handler = func(ctx context.Context, action rttool.Action) (rttool.Result, error) {
				calls = append(calls, action.Name)
				t.Log("chat tool", action.Name)
				switch action.Name {
				case discovery.LoadToolNamespace:
					v := dispatch.Execute(entry, ctx, w, action.Call, permissions.Action{})
					if slices.Contains(discovery.LoadedToolNamespaces(v.Content), "avatar") {
						return rttool.Result{Text: v.Content, Trusted: true, Retain: true}, nil
					}
				case "avatar.create":
					var args struct {
						Request string `json:"user_request"`
					}
					if json.Unmarshal([]byte(action.Arguments), &args) == nil && args.Request == w.Text {
						return rttool.Result{Text: `{"status":"awaiting_user","num_options":4}`}, nil
					}
				}
				t.Error("unexpected call or arguments", action.Name)
				return rttool.Result{IsError: true}, nil
			}
			sqltest.Require(t, a.Registry.Register(d))
			a.Tools = append(a.Tools, s.Name)
		}
	}
	out, err := c.run(w)
	sqltest.Require(t, err)
	if !slices.Equal(calls, []string{discovery.LoadToolNamespace, "avatar.create"}) || len(c.specs) != 1 {
		t.Fatal(calls, out.Final[0].Text())
	}
}
