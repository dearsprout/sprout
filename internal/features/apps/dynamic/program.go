package dynamic

import (
	"context"
	"slices"

	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	icons "github.com/dearsprout/sprout/internal/features/icons"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func InspectSource(ctx context.Context, source dynamicdata.Source) (dynamicdata.Source, dynamicdata.Definition, error) {
	page, err := icons.ExpandIllustrations(source.HTML, dynamicdata.MaxPage)
	if err != nil {
		return dynamicdata.Source{}, dynamicdata.Definition{}, err
	}
	source.HTML = page
	normalized, err := source.Normalize()
	if err != nil {
		return dynamicdata.Source{}, dynamicdata.Definition{}, err
	}
	if err := ValidatePageScripts(ctx, normalized.HTML); err != nil {
		return dynamicdata.Source{}, dynamicdata.Definition{}, err
	}
	definition, err := Inspect(ctx, normalized.Program)
	if err != nil {
		return normalized, definition, err
	}
	for _, rule := range normalized.Capabilities {
		if !slices.Contains(definition.Actions, rule.Action) || rule.ExpectsAction != "" && !slices.Contains(definition.Actions, rule.ExpectsAction) {
			return dynamicdata.Source{}, dynamicdata.Definition{}, recorderr.ErrInvalid
		}
	}
	definition.Capabilities = normalized.Capabilities
	return normalized, definition, nil
}
