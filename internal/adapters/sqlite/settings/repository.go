package settings

import "github.com/dearsprout/sprout/internal/adapters/sqlite/common"

// SettingsStore shares its parent database and transaction boundary.
type SettingsStore struct{ *common.DB }
