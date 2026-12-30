package browser

import "github.com/dearsprout/sprout/internal/adapters/sqlite/common"

// BrowserStore shares its parent database and transaction boundary.
type BrowserStore struct{ *common.DB }
