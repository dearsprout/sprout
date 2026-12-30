package goals

import "github.com/dearsprout/sprout/internal/adapters/sqlite/common"

// GoalsStore shares its parent database and transaction boundary.
type GoalsStore struct{ *common.DB }
