package codex_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/bootstrap/roles"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/skill"
	"github.com/dearsprout/sprout/internal/features/identity"
	role "github.com/dearsprout/sprout/internal/features/roles"
	roledata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/features/skins"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

// Build fresh declarations, including role-specific tools and conditional
// instructions. Re-reading the same frozen definitions would miss map ordering.
func TestRolePrefix(t *testing.T) {
	c := newConversation(t, false)
	w := c.claim("sample")
	docs, skills := identity.NewDocuments(t.TempDir()), &skill.Catalog{}
	// Continuations intentionally have a narrower tool grant.
	for _, continuation := range []string{"", "synthetic-account"} {
		var prefix []byte
		for i, runtime := range []string{"codex", "qoder", "antigravity", "codex"} {
			r := &roledata.Role{
				Work: w, Store: c.db, Log: c.db, Skills: skills, SkillNames: []string{"*"},
				Registry: tools.New(c.db, skills, nil, docs, nil, nil, tools.WithSkins(&skins.Service{})),
				Allowed:  func(context.Context, tool.Call) bool { return true },
				Agent: agent.Agent{ID: "chat", Model: agent.Model{Ref: "example", Runtime: runtime},
					Tools: []string{"*"}, Budget: agent.Budget{MaxSteps: 8}, Dynamic: []prompt.Dynamic{roles.Clock}},
			}
			if i%2 != 0 {
				r.Work.GoalCategory = "career"
			}
			r.Work.ConnectorContinuation = continuation
			role.Bind(r, docs)
			if err := roles.Blueprints()["chat"](c.ctx, r); err != nil {
				t.Fatal(err)
			}
			a := r.Agent
			defs := a.Registry.Definitions(c.ctx, r.Input.Scope, a.Tools)
			ri := prompt.RenderInput{Tools: map[string]bool{}}
			for _, d := range defs {
				ri.Tools[d.Name] = true
			}
			system, parts, err := agent.Render(c.ctx, a.Prompts, ri, a.Dynamic)
			if err != nil {
				t.Fatal(err)
			}
			body := strings.Join(parts, "\n")
			if strings.Contains(system, "{{assistant_home}}") || !strings.Contains(system, docs.AssistantHome()) {
				t.Fatal(runtime, "missing or unresolved assistant home in runtime prompt")
			}
			if len(defs) == 0 || system == "" || !strings.Contains(body, "UTC") || strings.Contains(body, "synthetic-account") != (continuation != "") || strings.Contains(body, `"career"`) != (i%2 != 0) {
				t.Fatal("missing declarations or dynamic context")
			}
			current, err := json.Marshal([]any{system, defs})
			if err != nil {
				t.Fatal(err)
			}
			if prefix != nil && !bytes.Equal(prefix, current) {
				t.Fatal("role instructions or tool schemas changed with dynamic input")
			}
			prefix = current
		}
	}
}
