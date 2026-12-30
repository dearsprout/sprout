package artifacts

import "github.com/dearsprout/sprout/internal/adapters/sqlite/common"

// ArtifactsStore shares its parent database and transaction boundary.
type ArtifactsStore struct{ *common.DB }
