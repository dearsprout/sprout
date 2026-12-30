package settings

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	"github.com/dearsprout/sprout/internal/config"
	process "github.com/dearsprout/sprout/internal/features/process/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

func TestInitialApprovalSettings(t *testing.T) {
	for _, raw := range []string{config.InitialConfig, providersFixture, externalFixture} {
		live, _, _ := testModelSettings(t, raw, func(_ string, overrides map[string]string) { overrides["SPROUT_SECURITY"] = "" })
		cfg := live.Catalogs.Load().Routes.Config
		fields := readSettings(t, Instance{LiveModels: live}, "security").Items
		model, voice := fields["security.approval.model.enabled"], fields["security.approval.voice.enabled"]
		if model.Value != true || voice.Value != false || model.Source != "default" || voice.Source != "default" || len(cfg.ReviewProviders) != 0 {
			t.Fatal(model, voice)
		}
		if (ModelConfiguration(cfg) != nil) != (raw == config.InitialConfig) {
			t.Fatal("text model readiness changed")
		}
	}
}

func TestRoleApprovalDispatch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		level p.Level
		want  p.Result
		calls int
	}{
		{"builtin", p.LevelAuto, p.Allow, 1},
		{"external", p.LevelAuto, p.Allow, 1},
		{"failed", p.LevelAuto, p.AskUser, 1},
		{"invalid", p.LevelAuto, p.AskUser, 1},
		{"timeout", p.LevelAuto, p.AskUser, 1},
		{"disabled", p.LevelAuto, p.AskUser, 0},
		{"ask", p.LevelAsk, p.AskUser, 0},
		{"full", p.LevelFull, p.Allow, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, "config.yaml")
			raw := providersFixture
			if tc.name == "external" {
				raw = externalFixture
			}
			if tc.name == "disabled" {
				raw += "security: {approval: {model: {enabled: false}}}\n"
			}
			sqltest.Require(t, os.WriteFile(path, []byte(raw), 0600))
			cfg, err := Load(home, path, map[string]string{"SPROUT_ROLES": "", "SPROUT_MODEL_PROVIDERS": "", "SPROUT_SECURITY": ""})
			sqltest.Require(t, err)
			db, ctx := sqltest.Database(t)
			session, err := db.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			_, err = db.Submit(ctx, work.Submission{SessionID: session.ID, Text: "查看草稿"})
			sqltest.Require(t, err)
			job, err := db.Claim(ctx, "test", time.Minute)
			sqltest.Require(t, err)
			if tc.level != p.LevelAuto {
				snap, err := db.PermissionSnapshot(ctx)
				sqltest.Require(t, err)
				sqltest.Require(t, db.SetPermissionDefaults(ctx, p.DefaultsChange{Revision: snap.Revision, Level: tc.level}))
			}
			const command = "ls /opt | cat"
			cmd, err := execcontract.ParseCommand(command)
			sqltest.Require(t, err)
			args, _ := json.Marshal(map[string]string{"command": command})
			call := tool.Call{Step: 1, ToolCall: llm.ToolCall{ID: "cmd", Name: "process.exec", Arguments: string(args)}}
			action := p.Action{Key: "1:cmd", Category: p.Exec, ScopeID: "exec", Origin: "local", Name: call.Name, Sensitive: true,
				Arguments: call.Arguments, Summary: command, Digest: [32]byte(process.CallDigest(call)), ExecReview: process.CommandReview(cmd)}
			cp := agent.Checkpoint{Version: 1, Runtime: "builtin", Model: "text/flash", PendingStep: 1, Pending: []llm.ToolCall{call.ToolCall}, InFlight: &agent.InFlightCall{ID: call.ID}}
			remote := &reviewScript{decision: p.Allow}
			reply := llmtest.Reply{Response: llm.Response{Message: llm.Text("assistant", `{"decision":"allow"}`)}}
			switch tc.name {
			case "external":
				cp.Runtime, cp.Model = "remote", "primary"
				ctx = context.WithValue(ctx, ReviewDriverKey{}, map[string]external.Driver{"remote": remote})
			case "failed":
				reply.Err = errors.New("unavailable")
			case "timeout":
				reply.Err = context.DeadlineExceeded
			case "invalid":
				reply.Response.Message = llm.Text("assistant", `{"decision":"allow","extra":"x"}`)
			}
			script := &llmtest.Script{Replies: []llmtest.Reply{reply, reply}}
			client, err := llm.NewClient(map[string]llm.ProviderRegistration{"text": {Provider: script, Models: []llm.ModelSpec{{Name: "flash"}}}})
			sqltest.Require(t, err)
			ctx = client.Pin(agent.WithSnapshot(ctx, agent.Snapshot{Cursor: cp}))
			// A hot replacement must not divert a review to the new connection.
			next, err := llm.NewClient(nil)
			sqltest.Require(t, err)
			client.Install(next, "text")
			_, reviewers, err := SecurityServices(cfg, nil, runtimetest.ReviewPrompts{}, db, nil, client)
			sqltest.Require(t, err)
			got, err := approval.NewConfiguredDispatcher(db, reviewers, cfg.Security.Approval).PrepareDispatch(ctx, job, action, cp)
			sqltest.Require(t, err)
			list, err := db.Approvals(ctx, session.ID, "", 10)
			sqltest.Require(t, err)
			if got.Result != tc.want || len(script.Requests)+len(remote.inputs) != tc.calls || (got.ModelReviewID != "") != (tc.calls == 1 && tc.want == p.Allow) || (len(list.Pending) == 1) != (tc.want == p.AskUser) || len(list.Recent) != 0 {
				t.Fatal(got, len(script.Requests), len(remote.inputs), list)
			}
			if tc.name == "disabled" && (reviewers.User != nil || reviewers.Website != nil) {
				t.Fatal("enabled disabled reviewer")
			}
			if tc.name == "external" && (len(remote.specs) != 1 || remote.specs[0].Model != "primary" || !remote.specs[0].Isolated) {
				t.Fatal("wrong external review")
			}
			if tc.name == "builtin" {
				q := script.Requests[0]
				if q.Model != "flash" || len(q.Tools) != 0 || !q.JSONMode || q.System != "judgment/user-authorization" || len(q.Messages) != 1 || !strings.Contains(q.Messages[0].Text(), command) {
					t.Fatal("wrong builtin review", q)
				}
				result, err := reviewers.Website(ctx, p.WebsiteReview{Origin: "https://example.org"})
				if err != nil || result != p.Allow || len(script.Requests) != 2 || script.Requests[1].System != "judgment/website-authorization" || reviewers.Voice != nil {
					t.Fatal(result, err)
				}
			}
		})
	}
}
