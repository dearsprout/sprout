package skill

import (
	"context"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"strings"
	"testing"
	"testing/fstest"
)

type enabled string

func (s enabled) Enabled(context.Context, string, agent.Scope) (string, bool, error) {
	return string(s), true, nil
}
func TestCommunitySkillSnapshot(t *testing.T) {
	fs := fstest.MapFS{"SKILL.md": {Data: []byte("---\nname: format-report\ndescription: Format a report.\nallowed-tools: process.exec\nmetadata:\n  requires: local_resources\n---\nRead the template.")}, "references/example.md": {Data: []byte("template")}}
	s, err := Parse(fs)
	if err != nil {
		t.Fatal(err)
	}
	k := NewKit([]Skill{s}, enabled(s.Version))
	text, err := k.Listing(t.Context(), prompt.RenderInput{})
	if err != nil || !strings.Contains(text, s.ID) || strings.Contains(text, "process.exec") {
		t.Fatal(text, err)
	}
	reg := tool.NewRegistry()
	if err = k.Register(reg, func(s string) string { return s }); err != nil {
		t.Fatal(err)
	}
	ex := tool.NewExecutor(reg, nil)
	var c tool.Call
	c.Name = "skill.open"
	c.Arguments = `{"id":"format-report"}`
	c.Version = "1"
	result, err := ex.Execute(t.Context(), c, tool.Chain{Allowed: k.ToolNames(), Authorize: []tool.Authorizer{func(context.Context, tool.Action) (hook.Decision, error) {
		return hook.Decision{Verdict: hook.Allow}, nil
	}}})
	if err != nil || !result.Retain || !strings.Contains(result.Text, s.Version) {
		t.Fatal(result, err)
	}
	fs["references/example.md"].Data = []byte("changed")
	if _, err = s.ReadResource("references/example.md"); err == nil {
		t.Fatal("unbound content")
	}
	if _, err = s.ReadResource("../SKILL.md"); err == nil {
		t.Fatal("escaped package")
	}
	for _, id := range []string{"bad--name", "Bad", "-bad", strings.Repeat("x", 65)} {
		fs["SKILL.md"].Data = []byte("---\nname: " + id + "\ndescription: something\n---\nbody")
		if _, err := Parse(fs); err == nil {
			t.Fatal(id)
		}
	}
}
