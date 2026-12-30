package apps

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
)

func (s *AppsStore) StaticPage(ctx context.Context, id, version string) (appsdata.StaticPage, error) {
	return transaction.LoadStaticPage(ctx, s.Pool, id, version)
}
