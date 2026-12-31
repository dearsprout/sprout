package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/features/assistant"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	models "github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	setuptools "github.com/dearsprout/sprout/internal/features/setup/tools"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestSetupTools(t *testing.T) {
	const raw = `version: 1
model_providers:
  private_account: {protocol: responses, base_url: "https://example.org/secret", api_key: key-private, models: [{name: first},{name: next}]}
  review: {protocol: chat_completions, base_url: "https://example.org/review", api_key: protected-key, models: [{name: sensitive}]}
roles:
  main: {provider: private_account, model: first}
  background: {provider: private_account, model: first}
  summary: {provider: private_account, model: first}
security:
  content_safety: {enabled: false, provider: review, model: sensitive}
`
	src, _, path := testModelSettings(t, raw)
	for _, d := range src.Current().RuntimeSources {
		d.Inspect = func(context.Context, string, bool) models.Runtime {
			return models.Runtime{Installed: true, LoggedIn: true, Status: "ready", Models: []models.RuntimeModel{{ID: "local"}, {ID: "/Users/owner/private"}}}
		}
	}
	lookups := 0
	svc := models.New(src, func(endpoint, key string) models.ListModels {
		if key != "key-private" {
			t.Fatal("security connection queried")
		}
		return func(context.Context) ([]string, error) {
			lookups++
			ids := []string{"new", "/Users/owner/model", "a@example.org", "https://private", "sk-leak"}
			for i := range 30 {
				ids = append(ids, fmt.Sprintf("page-%02d", i))
			}
			return ids, nil
		}
	}, nil, nil)
	db, ctx := sqltest.Database(t)
	cat, err := connector.New()
	sqltest.Require(t, err)
	r := tools.New(db, nil, nil, nil, nil, cat, tools.WithSetup(&setuptools.Service{Models: svc, Store: db, Programs: cat, LocalBytes: 1234, LocalVersion: "v1"}))
	session, err := db.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	_, err = db.Submit(ctx, w.Submission{Kind: "chat", SessionID: session.ID, Text: "帮我配置"})
	sqltest.Require(t, err)
	work, err := db.Claim(ctx, "setup", time.Minute)
	sqltest.Require(t, err)
	for _, mode := range []string{"primary", "side", "install", "voice", "scheduled", "background", "silent", "child", "delegated", "continuation", "model", "other"} {
		v := work
		if mode != "primary" && mode != "side" {
			v.ConnectorContinuation = `install:{"item":"browser","state":"installed"}`
		}
		switch mode {
		case "side":
			v.PrimarySession = false
			v.SessionKind = chat.SessionSideChat
		case "voice":
			v.VoiceCallID = "call"
		case "scheduled":
			v.Scheduled = true
		case "background":
			v.Background = true
		case "silent":
			v.BackgroundSilent = true
		case "delegated":
			v.DelegationContinuation = true
		case "model":
			v.ConnectorContinuation = "model:图片"
		case "child":
			v.Kind = "subagent"
		case "continuation":
			v.ConnectorContinuation = "连接"
		case "other":
			v.PrimarySession = false
		}
		count := 0
		for _, e := range r.Specs(ctx, v) {
			if strings.HasPrefix(e.Name, "setup.") {
				count++
			}
		}
		allowed := mode == "primary" || mode == "side" || mode == "install"
		load := sqltest.Invoke(r, ctx, v, tool.Call{ToolCall: llm.ToolCall{Name: "tool.load", Arguments: `{"paths":["setup"]}`}})
		if allowed && count != 5 || !allowed && count != 0 || strings.Contains(load, "setup.set_model") != allowed || strings.Contains(load, "setup.set_https") != allowed {
			t.Fatalf("%s count=%d load=%s", mode, count, load)
		}
		if mode == "install" && (v.ForegroundText() || v.MainText()) {
			t.Fatal("installation enabled unrelated foreground tools")
		}
	}
	call := func(name, args string) tool.Call {
		return tool.Call{ToolCall: llm.ToolCall{Name: "setup." + name, ID: "fixture", Arguments: args}, Step: 1}
	}
	invoke := func(name, args string) string { return sqltest.Invoke(r, ctx, work, call(name, args)) }
	status, _ := r.LookupEntry("setup.get_status")
	if !r.Annotations(work, call("get_status", "{}")).ReadOnly {
		t.Fatal("setup.get_status must be read-only")
	}
	if fact := status.Guidance(ctx, work); !strings.Contains(fact, "听写") || strings.Contains(fact, "主聊") {
		t.Fatal(fact)
	}
	initial := invoke("get_status", "{}")
	if strings.Contains(initial, "candidates") || lookups != 0 {
		t.Fatal(initial)
	}
	var view models.SetupModels
	body := invoke("get_status", `{"role":"main"}`)
	for _, secret := range []string{"private_account", "protected-key", "key-private", "example.org", "https://", "owner", "sk-leak", "sensitive"} {
		if strings.Contains(body, secret) {
			t.Fatal(body)
		}
	}
	if json.Unmarshal([]byte(body), &view) != nil || len(view.Roles) != 11 || len(view.Accounts) != 2 || view.Roles[data.Main].Provider != "p1" || slices.Contains(view.Roles[data.Main].Options, "p2") || !slices.Contains(view.Candidates["p1"], "new") || !slices.Equal(view.Candidates["r1"], []string{"local"}) {
		t.Fatal(body)
	}
	if result := invoke("request_model", `{"role":"main"}`); !strings.Contains(result, `"available":true`) {
		t.Fatal(result)
	}
	if result := invoke("request_model", `{"role":"video"}`); !strings.Contains(result, `"kind":"model_setup"`) {
		t.Fatal(result)
	}
	ids, err := db.WaitingConnectors(ctx)
	sqltest.Require(t, err)
	if !slices.Equal(ids, []string{"model:video"}) {
		t.Fatal(ids)
	}
	for _, args := range []string{`{"item":"external"}`, `{"item":"local_qwen_asr","url":"https://example.org"}`, `{"item":"local_qwen_asr","version":"v2"}`} {
		if _, ok, e := r.ApprovalFor(ctx, work, 1, call("install", args)); ok && e == nil {
			t.Fatal(args)
		}
	}
	inst, ok, err := r.ApprovalFor(ctx, work, 1, call("install", `{"item":"local_qwen_asr"}`))
	if err != nil || !ok || inst.ScreenOnly || !strings.Contains(inst.Summary, "下载约 1 MB") || !strings.Contains(inst.Summary, "GitHub") {
		t.Fatal(inst, err)
	}
	for _, v := range []models.SetupChoice{{Revision: view.Revision, Roles: []data.Role{data.Main}, Provider: "p2", Model: "sensitive"}, {Revision: view.Revision, Roles: []data.Role{data.Main}, Provider: "p1", Model: "outside"}, {Revision: view.Revision, Roles: []data.Role{data.Main}, Provider: "p1", Runtime: "r1", Model: "first"}} {
		if _, err := svc.SetupSelection(ctx, v); err == nil {
			t.Fatal(v)
		}
	}
	for _, tc := range []struct{ args, message string }{
		{`"roles":["main"],"model":"local"`, "r1、r2、r3"},
		{`"roles":["main"],"model":"not-found"`, "没有该模型"},
		{`"roles":["main","speech"],"model":"next"`, "听写"},
		{`"roles":["main","call"],"runtime":"r1","model":"local"`, "通话"},
		{`"roles":["main","image"],"runtime":"r1","model":"local"`, "图片"},
		{`"roles":[],"model":"next"`, "无法选择"},
		{`"roles":["feed"],"model":"next"`, "无法选择"},
	} {
		c := call("set_model", fmt.Sprintf(`{%s,"revision":%d}`, tc.args, view.Revision))
		if _, _, err := r.ApprovalFor(ctx, work, c.Step, c); err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Fatal(tc, err)
		}
	}
	old := call("set_model", fmt.Sprintf(`{"role":"main","model":"next","revision":%d}`, view.Revision))
	if _, ok, _ := r.ApprovalFor(ctx, work, old.Step, old); ok || !strings.Contains(invoke("set_model", old.Arguments), "missing roles") {
		t.Fatal("old role field accepted")
	}
	late, err := svc.SetupSelection(ctx, models.SetupChoice{Revision: view.Revision, Roles: []data.Role{data.Main}, Model: "page-29"})
	if err != nil || late.Provider != "p1" || slices.Contains(view.Candidates["p1"], "page-29") {
		t.Fatal("missing later-page source", err)
	}
	c := call("set_model", fmt.Sprintf(`{"roles":["main","background","main"],"model":"next","revision":%d}`, view.Revision))
	action, ok, err := r.ApprovalFor(ctx, work, c.Step, c)
	if err != nil || !ok || !action.Setup() || action.ScreenOnly {
		t.Fatal(action, err)
	}
	for _, label := range []string{action.CardTitle, action.Summary} {
		if !strings.Contains(label, "主聊、后台") || strings.Count(label, "主聊") != 1 || !strings.Contains(label, "next") {
			t.Fatal(label)
		}
	}
	if !strings.Contains(action.Summary, "p1") {
		t.Fatal(action.Summary)
	}
	action.FullApproved = true
	action.Arguments = c.Arguments + " "
	sqltest.InvokeAuthorized(r, ctx, work, c, action)
	if b, _ := os.ReadFile(path); string(b) != raw {
		t.Fatal("unbound or invalid call changed config")
	}
	action.Arguments = c.Arguments
	result := sqltest.InvokeAuthorized(r, ctx, work, c, action)
	var report models.SetupResult
	sqltest.Require(t, json.Unmarshal([]byte(result.Content), &report))
	if !slices.Equal(report.Changed, []data.Role{data.Main, data.Background}) || len(report.Before) != 11 || len(report.After) != 11 || report.After["feed"].Model != "first" || report.After[data.Summary].Model != "first" {
		t.Fatal(result.Content)
	}
	if !strings.Contains(result.Content, `"applied":true`) || svc.SetupRoles()[data.Main].Model != "next" || src.Current().Revision == view.Revision {
		t.Fatal(result)
	}
	if _, _, err := r.ApprovalFor(ctx, work, c.Step, c); err == nil {
		t.Fatal("stale revision")
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "provider: review, model: sensitive") || !strings.Contains(string(b), "api_key: key-private") {
		t.Fatal("other settings changed")
	}
}

func TestSetupVendorRoles(t *testing.T) {
	cfg := models.Configure(models.Snapshot{}, nil, "")
	for _, v := range cfg.Vendors {
		count := map[string]int{"bailian_token_plan": 9, "bailian": 8, "openai": 7, "minimax": 4, "custom": 4, "local": 4}[v.ID]
		if count == 0 || len(v.Roles) != count || !slices.Contains(v.Roles, data.Main) {
			t.Fatal(v)
		}
	}
}

func TestSetupNamedRoles(t *testing.T) {
	const base = `version: 1
model_providers:
  text: {protocol: responses, base_url: "https://example.org/v1", api_key: fixture-key, models: [{name: base},{name: worker},{name: brief},{name: target}]}
runtimes:
  private_runtime: {type: codex}
roles:
`
	const defaults = `  main: {provider: text, model: base}
  background: {provider: text, model: worker}
  summary: {provider: text, model: brief}
`
	const primary = "  main: {runtime: private_runtime, model: old, thinking: high, builtin: {provider: text, model: base}}\n"
	const external = primary + "  background: {builtin: {provider: text, model: worker}}\n  summary: {builtin: {provider: text, model: brief}}\n"
	for _, tc := range []struct {
		name, config, source, model string
		roles, changed              []data.Role
		pinned                      []string
	}{
		{"main", external, "", "new", []data.Role{data.Main}, []data.Role{data.Main}, []string{"background", "summary"}},
		{"background", external, "r1", "new", []data.Role{data.Background}, []data.Role{data.Background}, []string{"browser", "feed", "organize"}},
		{"multiple", external, "r1", "new", []data.Role{data.Background, data.Main, data.Background}, []data.Role{data.Background, data.Main}, []string{"summary", "browser", "feed", "organize"}},
		{"all selectable text", external, "r1", "new", []data.Role{data.Main, data.Background, data.Summary, data.Browser}, []data.Role{data.Main, data.Background, data.Summary, data.Browser}, []string{"feed", "organize"}},
		{"builtin main to external", "", "r1", "new", []data.Role{data.Main}, []data.Role{data.Main}, []string{"background", "summary"}},
		{"builtin summary", "", "p1", "target", []data.Role{data.Summary}, []data.Role{data.Summary}, nil},
		{"builtin to external", "", "r1", "new", []data.Role{data.Background}, []data.Role{data.Background}, []string{"browser", "feed", "organize"}},
		{"external to builtin", external, "", "target", []data.Role{data.Main}, []data.Role{data.Main}, []string{"background", "summary"}},
		{"builtin override", "", "p1", "target", []data.Role{data.Main, data.Background}, []data.Role{data.Main, data.Background}, nil},
		{"partial", primary + "  background: {model: special, builtin: {provider: text, model: worker}}\n  summary: {runtime: builtin, provider: text, model: brief}\n", "r1", "new", []data.Role{data.Main}, []data.Role{data.Main}, []string{"background"}},
		{"same actual", strings.Replace(external, ", thinking: high", "", 1), "r1", "old", []data.Role{data.Background}, []data.Role{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.config == "" {
				tc.config = defaults
			}
			const review = "security:\n  content_safety: {enabled: false, provider: text, model: target}\n"
			src, _, path := testModelSettings(t, base+tc.config+review)
			if !src.Current().Connections["text"].UsedBySecurity || src.Current().Accounts[0].Editable {
				t.Fatal("shared account must remain protected")
			}
			svc := models.New(src, func(string, string) models.ListModels { return nil }, nil, nil)
			for i, d := range src.Current().RuntimeSources {
				d.Inspect = func(context.Context, string, bool) models.Runtime {
					if i != 0 {
						return models.Runtime{Status: "not_installed"}
					}
					return models.Runtime{Status: "ready", LoggedIn: true, Installed: true, Models: []models.RuntimeModel{{ID: "old", Thinking: []string{"high"}}, {ID: "new", Thinking: []string{"high"}}}}
				}
			}
			if tc.name == "external to builtin" {
				status, err := svc.SetupStatus(t.Context(), data.Main, 0)
				sqltest.Require(t, err)
				if !slices.Contains(status.Candidates["p1"], "base") || !slices.Contains(status.Candidates["r1"], "old") || status.Roles[data.Main].EmptyReason != "" || status.Roles["feed"].EmptyReason == "" {
					t.Fatalf("unexpected shared candidates: %+v", status)
				}
			}
			if tc.name == "main" {
				status, err := svc.SetupStatus(t.Context(), "", 0)
				sqltest.Require(t, err)
				if !status.Roles[data.Main].Explicit || status.Roles[data.Summary].Follows != "main" || status.Roles[data.Background].Explicit || status.Roles[data.Browser].Follows != "background" || !status.Roles["feed"].Available || status.Roles["organize"].ThinkingFrom != "background" {
					t.Fatal("wrong inheritance projection")
				}
			}
			before := src.Catalogs.Load()
			v := models.SetupChoice{Revision: src.Current().Revision, Roles: tc.roles, Model: tc.model}
			if strings.HasPrefix(tc.source, "r") {
				v.Runtime = tc.source
			} else {
				v.Provider = tc.source
			}
			plan, err := svc.SetupSelection(t.Context(), v)
			sqltest.Require(t, err)
			out, err := svc.SetupSet(t.Context(), plan)
			sqltest.Require(t, err)
			if len(out.Before) != 11 || len(out.After) != 11 || !slices.Equal(out.Changed, tc.changed) {
				t.Fatal(out)
			}
			after := src.Catalogs.Load()
			planning := func(defs assistant.Registry) string {
				rt := &assistant.Runtime{}
				rt.SetAgents(func() assistant.Registry { return defs })
				return rt.Editorial().Named(t.Context(), "feed_planning").Model.Ref
			}
			if tc.name == "builtin summary" {
				// A later explicit settings-page assignment resumes ordinary seat selection.
				_, err := svc.Assign(t.Context(), out.Revision, data.Summary, data.Selection{Runtime: "builtin", ProviderID: "text", ModelID: "target"})
				sqltest.Require(t, err)
				if planning(src.Catalogs.Load().Agents) != "text/worker" {
					t.Fatal("settings assignment retained a setup-only seat override")
				}
			}
			_, restored, err := src.Resolve(t.Context(), after.Snapshot)
			sqltest.Require(t, err)
			if want := planning(before.Agents); want == "" || planning(after.Agents) != want || planning(restored) != want || tc.config == "" && want != "text/brief" {
				t.Fatal("planning seats changed", want, planning(after.Agents), planning(restored))
			}
			for role, agent := range map[data.Role]string{data.Main: "chat", data.Background: "subagent", data.Summary: "title", data.Browser: "browser", "feed": "feed", "organize": "goal_bookkeeping"} {
				a, b := before.Agents[agent].Agent.Model, after.Agents[agent].Agent.Model
				if slices.Contains(tc.roles, role) {
					if out.After[role].Model != tc.model || b.Ref != tc.model && b.Ref != "text/"+tc.model {
						t.Fatal(role, out.After[role], b)
					}
					continue
				}
				if out.Before[role] != out.After[role] || a.Ref != b.Ref || a.Thinking != b.Thinking || out.Before[role].Runtime != out.After[role].Runtime {
					t.Fatal(role, a, b, out)
				}
				if (before.Routes.Config.Roles[string(role)] != after.Routes.Config.Roles[string(role)]) != slices.Contains(tc.pinned, string(role)) {
					t.Fatalf("%s unexpected override in %+v", role, after.Routes.Config.Roles)
				}
			}
			raw, err := os.ReadFile(path)
			sqltest.Require(t, err)
			if !strings.Contains(string(raw), "api_key: fixture-key") || !strings.Contains(string(raw), review) {
				t.Fatal("unexpected account edit")
			}
			report, _ := json.Marshal(out)
			for _, secret := range []string{"fixture-key", "example.org", "private_runtime", "options", "follows"} {
				if strings.Contains(string(report), secret) {
					t.Fatal(string(report))
				}
			}
		})
	}
}
