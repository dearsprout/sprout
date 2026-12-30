package skills

import (
	"context"
	"encoding/json"
	"strings"

	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	rendered "github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

// SkillGuidance refreshes the discovery hint using the captured task revision.
func SkillGuidance(ctx context.Context, base string, catalogue []skills.Skill) string {
	prefix := promptdata.Resolve(ctx, "session/skill-guidance")
	if prefix != "" {
		base, _, _ = strings.Cut(base, "\n"+prefix)
	}
	if len(catalogue) == 0 {
		return base
	}
	manifest, err := skills.Listing(catalogue)(ctx, rendered.RenderInput{})
	if err != nil || manifest == "" {
		return base
	}
	return base + "\n" + prefix + manifest
}

func SkillUses(items []agent.Item) map[string]string {
	var used map[string]string
	calls := map[string]tool.Call{}
	for _, it := range items {
		for _, c := range it.Calls() {
			calls[c.ID] = c
		}
		if it.Role != "tool" {
			continue
		}
		c := calls[it.CallID()]
		if c.Name != "skill.open" && c.Name != "skill.read" {
			continue
		}
		var arg struct{ ID string }
		var result struct {
			Body    *string
			Version string
		}
		if json.Unmarshal([]byte(c.Arguments), &arg) == nil && arg.ID != "" && json.Unmarshal([]byte(it.Text()), &result) == nil && result.Body != nil {
			if used == nil {
				used = map[string]string{}
			}
			used[arg.ID] = result.Version
		}
	}
	return used
}
