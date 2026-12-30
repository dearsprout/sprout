package apps

import (
	"context"
	"sync"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	d "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
)

// AppsStore shares its parent database and transaction boundary.
type AppsStore struct {
	*common.DB
	BindCapabilities func(context.Context) d.Host
	actions          sync.Map
}
