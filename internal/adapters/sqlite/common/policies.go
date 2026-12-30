package common

import (
	"context"

	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	appsops "github.com/dearsprout/sprout/internal/features/apps/contract"
	programsops "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	browserreportops "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	delegationops "github.com/dearsprout/sprout/internal/features/delegation/contract"
	feedops "github.com/dearsprout/sprout/internal/features/feed/contract"
	goalops "github.com/dearsprout/sprout/internal/features/goals/contract"
	ideasops "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactiveops "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	processops "github.com/dearsprout/sprout/internal/features/process/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	schedulesops "github.com/dearsprout/sprout/internal/features/schedules/contract"
)

// Policies holds domain operations supplied at assembly time. The database and
// every transaction opened on it share the same immutable set.
type Policies struct {
	VideoCover     func(context.Context, []byte) ([]byte, error)
	VideoFrame     func(context.Context, []byte, float64) ([]byte, error)
	Goals          goalops.SchedulePolicy
	Proactivity    proactiveops.Operations
	Activity       activitydata.Operations
	BrowserReport  browserreportops.Operations
	Delegation     delegationops.Operations
	NewPublication func(proactiveops.PublicationStore, ideasops.Operations) proactiveops.PublicationService
	Feed           feedops.Operations
	Ideas          ideasops.Operations
	Process        processops.Operations
	Schedules      schedulesops.Operations
	Apps           appsops.Operations
	Programs       programsops.Operations
	Prompts        promptdata.Operations
}
