package work

import (
	"sync"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
)

// WorkStore shares its parent database and transaction boundary.
type WorkStore struct {
	*common.DB
	threads        sync.Map
	ModelAvailable func(string) bool
}
