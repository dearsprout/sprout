package activity

import "github.com/dearsprout/sprout/internal/adapters/sqlite/common"

// ActivityStore shares its parent database and transaction boundary.
type ActivityStore struct{ *common.DB }
