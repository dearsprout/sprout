package chat_test

import (
	"context"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/bootstrap/roles"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/skill"
	"github.com/dearsprout/sprout/internal/features/identity"
	role "github.com/dearsprout/sprout/internal/features/roles"
	roledata "github.com/dearsprout/sprout/internal/features/roles/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestChatAndVoiceClockOutsidePrefix(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	w, err := s.Submit(ctx, work.Submission{SessionID: sid, Text: "几点"})
	sqltest.Require(t, err)
	w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
	docs := identity.NewDocuments(t.TempDir())
	for _, runtime := range []string{"builtin", "external"} {
		for _, voice := range []string{"", "handoff"} {
			w.VoiceCallID = voice
			r := &roledata.Role{Work: w, Store: s, Log: s, Skills: &skill.Catalog{}, SkillNames: []string{"*"},
				Registry: tools.New(s, nil, nil, docs, nil, nil),
				Allowed:  func(context.Context, tool.Call) bool { return true },
				Agent:    agent.Agent{ID: "chat", Model: agent.Model{Runtime: runtime, Ref: "test"}, Tools: []string{"*"}, Budget: agent.Budget{MaxSteps: 8}}}
			role.Bind(r, docs)
			sqltest.Require(t, roles.Blueprints()[roles.Key(w)](ctx, r))
			if f := r.Agent.Fragments[0]; f.ID != "clock" || !f.EachTurn {
				t.Fatal(f)
			}
			var prefix string
			for _, zone := range []string{"Asia/Shanghai", "America/New_York"} {
				z, err := s.UserTimeZone(ctx)
				sqltest.Require(t, err)
				_, err = s.SetUserTimeZone(ctx, zone, z.Revision)
				sqltest.Require(t, err)
				system, parts, err := agent.Render(ctx, r.Agent.Prompts, prompt.RenderInput{}, r.Agent.Dynamic)
				sqltest.Require(t, err)
				if system == "" || (prefix != "" && prefix != system) || strings.Contains(system, zone) || !strings.Contains(parts[0], zone) || !strings.Contains(parts[0], "星期") {
					t.Fatal(runtime, voice, parts[0])
				}
				prefix = system
			}
		}
	}
}
