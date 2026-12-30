package chat

import (
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"sync"
)

// ChatStore shares its parent database and transaction boundary.
type ChatStore struct {
	*common.DB
	videoMu  sync.Mutex
	decoding map[videoRun]int
}
