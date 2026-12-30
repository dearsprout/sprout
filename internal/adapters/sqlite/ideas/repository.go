package ideas

import "github.com/dearsprout/sprout/internal/adapters/sqlite/common"

// IdeasStore shares its parent database and transaction boundary.
type IdeasStore struct{ *common.DB }
