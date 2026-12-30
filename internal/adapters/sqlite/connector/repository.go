package connector

import "github.com/dearsprout/sprout/internal/adapters/sqlite/common"

// ConnectorStore shares its parent database and transaction boundary.
type ConnectorStore struct{ *common.DB }
