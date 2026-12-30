package voice

import "github.com/dearsprout/sprout/internal/adapters/sqlite/common"

// VoiceStore shares its parent database and transaction boundary.
type VoiceStore struct{ *common.DB }
