package inventory

import (
	"context"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func Describe(ctx context.Context, entries *rttool.Index[assistantdata.Entry], hasImages, hasVideos bool) []proactivitydata.ResearchTool {
	result := make([]proactivitydata.ResearchTool, 0, entries.Len())
	for _, name := range entries.Names() {
		e := entries.Get(name)
		effect := "read"
		if e.Mode == tooldata.Change {
			effect = "may_change_state"
		}
		availability := "registered_not_verified"
		if (e.Provider == tooldata.Image || e.Provider == tooldata.Avatar) && !hasImages || e.Provider == tooldata.Video && !hasVideos {
			availability = "not_configured"
		}
		result = append(result, proactivitydata.ResearchTool{Name: name, Description: e.Description(ctx), Effect: effect, Availability: availability, ApprovalHandler: e.Approval != nil || e.Resolve != nil, ForegroundOnly: e.ForegroundOnly(), InstallationRequired: e.Scope == tooldata.Installed})
	}
	return result
}
