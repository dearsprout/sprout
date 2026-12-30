package process

import "github.com/dearsprout/sprout/internal/adapters/sqlite/common"

// ProcessStore shares its parent database and transaction boundary.
type ProcessStore struct{ *common.DB }
