package feed

import "github.com/dearsprout/sprout/internal/adapters/sqlite/common"

// FeedStore shares its parent database and transaction boundary.
type FeedStore struct{ *common.DB }
