package api

import (
	context "context"
	capability "github.com/dearsprout/sprout/internal/capabilities/skill"
)

type Directory interface {
	List(ctx context.Context) ([]capability.View, error)
	Update(ctx context.Context, id string, change capability.Change) (capability.View, error)
}

func Empty() Directory { return &capability.Catalog{} }
