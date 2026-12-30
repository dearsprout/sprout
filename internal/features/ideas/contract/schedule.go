package contract

import workdata "github.com/dearsprout/sprout/internal/features/work/contract"

type ScheduleFacts struct {
	LastDay          string
	Pending, Changed bool
}

const WorkKind = workdata.KindIdeas
