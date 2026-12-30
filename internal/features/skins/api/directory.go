// Package api exposes only client operations. Installation, colour writes
// and work-scoped cards stay private to interactive chat.
package api

import (
	"context"

	"github.com/dearsprout/sprout/internal/features/skins"
)

type Directory interface {
	List(context.Context) (skins.View, error)
	Select(ctx context.Context, revision *int64, id, source *string) (skins.View, error)
	Asset(id, fingerprint, file string) (skins.Asset, bool)
}
