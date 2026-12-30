package notification

import "github.com/dearsprout/sprout/internal/adapters/sqlite/common"

// NotificationStore shares its parent database and transaction boundary.
type NotificationStore struct{ *common.DB }
