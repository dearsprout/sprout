package contract

import (
	"time"

	"github.com/dearsprout/sprout/internal/runtime/job/progress"
)

const TitleLimit = 60

type TaskQuery struct {
	SessionID, CoordinatorID, ID string
	FinishedLimit                int
}

// TaskRecord excludes the execution context, model, routing and approval IDs.
// Only a detail lookup needs the full task text.
type TaskRecord struct {
	Progress                      progress.Snapshot
	ID, Role, Title, State, Phase string
	Text, Result, Error           string
	AwaitingApproval              bool
	CreatedAt, UpdatedAt          time.Time
	FinishedAt                    *time.Time
}
