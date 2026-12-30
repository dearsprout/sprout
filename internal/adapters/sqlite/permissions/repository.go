package permissions

import "github.com/dearsprout/sprout/internal/adapters/sqlite/common"

// PermissionsStore shares its parent database and transaction boundary.
type PermissionsStore struct{ *common.DB }
