package tools

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/extensions"
	"github.com/dearsprout/sprout/internal/adapters/connector"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

type cliDevices struct{ connectorDevices }

func (cliDevices) LocalPermissions(context.Context, string) (string, map[string]string, error) {
	return "", map[string]string{}, nil
}

type cliCard struct{ Store }

func (*cliCard) PermissionPolicy(context.Context) (p.Snapshot, error) {
	return p.Snapshot{Revision: 1, Defaults: p.Defaults{Level: p.LevelAuto}}, nil
}

func (*cliCard) WaitForConnector(context.Context, workdata.Work, string, string) error { return nil }

func TestCLIConnectorTools(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	dir := filepath.Join(home, "extensions", "connectors", "github")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"manifest.yaml", "connector.yaml", "CONNECTOR.md", "icon.png"} {
		raw, err := extensions.Connectors.ReadFile("connectors/github/" + name)
		if err != nil {
			t.Fatal(err)
		}
		// Use the real package with a stubbed process.
		if name == "manifest.yaml" {
			head, _, _ := strings.Cut(string(raw), "  install:")
			_, tail, _ := strings.Cut(string(raw), "\nactions:")
			raw = []byte(strings.Replace(head, "binary: gh", "binary: true", 1) + "actions:" + tail)
		}
		if err = os.WriteFile(filepath.Join(dir, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	catalog, _ := connector.New()
	catalog, err := catalog.WithBuiltins(cliDevices{}, home, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	connected := false
	run := func(_ context.Context, p cc.CLIProcess) (int, error) {
		if p.Argv[0] == "auth" {
			if !connected {
				return 1, nil
			}
			return 0, nil
		}
		io.WriteString(p.Stdout, `[{"value":42}]`)
		return 0, nil
	}
	catalog, err = catalog.WithCLI(ctx, []string{"github"}, extensions.Connectors, home, t.TempDir(), run, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := catalog.Get(ctx, "github")
	if err != nil || entry.Name != "GitHub" || entry.Connection.Type != "sign_in" || entry.Connection.SignInType != "device_code" {
		t.Fatal(entry, err)
	}
	if _, mime, err := catalog.Icon("github", false); err != nil || mime != "image/png" {
		t.Fatal("missing package icon", mime, err)
	}
	r := New(&cliCard{}, nil, nil, nil, nil, catalog)
	work := workdata.Work{Submission: workdata.Submission{Kind: "chat", ID: "demo", SessionID: "thread"}}
	call := func(name, args string) tool.Call {
		return tool.Call{ToolCall: llm.ToolCall{Name: "connector." + name, ID: "id", Arguments: args}, Step: 1}
	}
	const target = `{"connector_id":"github"}`
	for name, want := range map[string]string{"list_commands": "--json", "list_accounts": "未连接", "connect": "connector_connect", "search": "github"} {
		args := target
		if name == "search" {
			args = `{"query":"gh"}`
		}
		if got := r.Execute(ctx, work, call(name, args)); !strings.Contains(got, want) {
			t.Fatal(name, got)
		}
	}
	if guide := r.Entries.Get("connector.invoke").Guidance(ctx, work); strings.Count(guide, "GitHub（connector_id=github，未连接）") != 1 {
		t.Fatal(guide)
	}
	connected = true
	// Rebuild to clear the disconnected status cache.
	base, _ := connector.New()
	base, err = base.WithBuiltins(cliDevices{}, home, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err = base.WithCLI(ctx, []string{"github"}, extensions.Connectors, home, t.TempDir(), run, nil)
	if err != nil {
		t.Fatal(err)
	}
	r = New(&cliCard{}, nil, nil, nil, nil, catalog)
	for _, tc := range []struct{ args, mode, method string }{
		{`["pr","list","-R","o/r"]`, "allow", "pr.read"},
		{`["pr","merge","9","-R","o/r"]`, "ask", "pr.write"},
		{`["--global","pr","list"]`, "ask", ""},
		{`["api","/repos/o/r"]`, "ask", ""},
	} {
		c := call("invoke", `{"connector_id":"github","argv":`+tc.args+"}")
		a, need, err := r.ApprovalFor(ctx, work, c.Step, c)
		if err != nil || !need || a.ConnectorMode != tc.mode || !strings.Contains(a.Summary, tc.args) || !strings.HasPrefix(a.Summary, "GitHub · ") || !strings.Contains(a.Operation, tc.args) || !strings.Contains(a.Operation, `"method":"`+tc.method+`"`) {
			t.Fatal(a, err)
		}
		if got := r.ExecuteAuthorized(ctx, work, c, a); got.Outcome != toolresult.ToolCompleted || !strings.Contains(got.Content, `"stdout":[{"value":42}]`) {
			t.Fatal(got)
		}
		sub := work
		sub.Kind = "subagent"
		action, _, err := r.ApprovalFor(ctx, sub, c.Step, c)
		if tc.mode == "allow" && (err != nil || !action.BackgroundConnectorRead) || tc.mode != "allow" && err == nil {
			t.Fatal(tc, action, err)
		}
	}
	oversized := `{"connector_id":"github","argv":["pr","list","` + strings.Repeat("x", tool.MaxToolArguments) + `"]}`
	invoke := r.Entries.Get("connector.invoke")
	if _, err := invoke.Validate(invoke.Fields, call("invoke", oversized)); err == nil {
		t.Fatal("accepted oversized connector arguments")
	}
	for _, args := range []string{`"argv":null`, `"argv":[null]`, `"argv":[]`, `"argv":["pr"],"arguments":{}`, `"command":"pr","argv":["list"]`, `"argv":["pr"],"account_id":""`, `"arguments":{}`} {
		c := call("invoke", `{"connector_id":"github",`+args+"}")
		if got := r.Execute(ctx, work, c); !json.Valid([]byte(got)) || !strings.Contains(got, "error") {
			t.Fatal(args, got)
		}
	}
}
