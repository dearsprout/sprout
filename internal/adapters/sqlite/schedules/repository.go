package schedules

import "github.com/dearsprout/sprout/internal/adapters/sqlite/common"

// SchedulesStore shares its parent database and transaction boundary.
type SchedulesStore struct{ *common.DB }
