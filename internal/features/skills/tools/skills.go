package tools

import (
	"context"
	"errors"
	"io/fs"

	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type Tools struct {
	*assistantdata.Registration
	Skills *skills.Catalog
}

func (r *Tools) RegisterSkills() {
	for _, spec := range []struct {
		Name, description string
		policy            tooldata.Policy
		Fields            []rttool.Field
	}{
		{"skill.open", "tools/skill-open", tooldata.Use(tooldata.Serial, tooldata.Shared, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.Skill, "打开技能", tooldata.Generic, tooldata.NoActivity)).WithReceipt(tooldata.TrustedReceipt), []rttool.Field{rttool.Required("id")}},
		{"skill.read", "tools/skill-read", tooldata.Use(tooldata.Serial, tooldata.Shared, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.ReadResource, "读取", tooldata.Generic, tooldata.NoActivity)).WithReceipt(tooldata.TrustedReceipt), []rttool.Field{rttool.Required("id"), rttool.Required("path")}},
	} {
		r.Add(spec.Name, spec.description, spec.policy, spec.Fields, func(ctx context.Context, _ assistantdata.Invocation, a rttool.Arguments) (any, error) {
			item, err := r.Skills.Open(ctx, a.Text("id"))
			if err != nil {
				return nil, err
			}
			path := a.Text("path")
			if spec.Name == "skill.read" && path == "" {
				return nil, rttool.InputError("missing resource path")
			}
			result, err := skills.Receipt(item, path)
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) {
				return nil, rttool.InputError("available skill text resource not found")
			}
			if err != nil {
				return nil, err
			}
			if err = r.Skills.CheckUses(ctx, map[string]string{item.ID: item.Version}); err != nil {
				return nil, err
			}
			return result, nil
		})
	}
}
