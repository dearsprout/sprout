package policies

import (
	"github.com/dearsprout/sprout/internal/adapters/exec/video"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/features/activity"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	appsapi "github.com/dearsprout/sprout/internal/features/apps/api"
	appsops "github.com/dearsprout/sprout/internal/features/apps/contract"
	programs "github.com/dearsprout/sprout/internal/features/apps/dynamic"
	programsops "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	browserreportops "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	"github.com/dearsprout/sprout/internal/features/delegation"
	delegationops "github.com/dearsprout/sprout/internal/features/delegation/contract"
	"github.com/dearsprout/sprout/internal/features/feed"
	feedops "github.com/dearsprout/sprout/internal/features/feed/contract"
	"github.com/dearsprout/sprout/internal/features/goals"
	icons "github.com/dearsprout/sprout/internal/features/icons/contract"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasops "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"github.com/dearsprout/sprout/internal/features/ideas/publication"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactiveops "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	process "github.com/dearsprout/sprout/internal/features/process"
	processops "github.com/dearsprout/sprout/internal/features/process/contract"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/features/schedules"
	schedulesops "github.com/dearsprout/sprout/internal/features/schedules/contract"
)

func New() *common.Policies {
	displays := toolDisplays()
	return &common.Policies{
		VideoCover: video.Cover,
		VideoFrame: video.ThumbnailAt,
		Goals:      goals.Schedule(),
		Proactivity: proactiveops.Operations{
			Gate:                proactivity.AutomaticGate,
			Observe:             proactivity.Observe,
			AlreadyEvaluated:    proactivity.AlreadyEvaluated,
			ModelFailureReasons: proactivity.ModelFailureReasons,
			UnfinishedReasons:   proactivity.UnfinishedReasons,
			NextCheck:           proactivity.NextCheck,

			ObservationTrigger: proactivity.ObservationTrigger,
			ContextSnapshot:    proactivity.ContextSnapshot,
			PrepareContext:     proactivity.PrepareContext,
			AppContent:         proactivity.AppContent,
			AddApp:             proactivity.AddApp,
			ProjectHistory:     proactivity.ProjectHistory,
			ProjectIdeaHistory: proactivity.ProjectIdeaHistory,
			IncludeIdeas:       proactivity.IncludeIdeas,

			MaintenanceCandidates:        proactivity.MaintenanceCandidates,
			CheckMaintenanceResults:      proactivity.CheckMaintenanceResults,
			CompareMaintenanceCandidates: proactivity.CompareMaintenanceCandidates,
			MergeExclusions:              proactivity.MergeExclusions,

			SettleSelection: proactivity.SettleSelection,
			NextEvaluation:  proactivity.NextEvaluation,
			PlanDelivery:    proactivity.PlanDelivery,
			RejectionReason: proactivity.RejectionReason,
			DeliveryTime:    proactivity.DeliveryTime,
		},
		Activity: activitydata.Operations{Displays: displays, Project: func(s activitydata.Snapshot) activitydata.Projection {
			for i := range s.Tools {
				s.Tools[i].Display = displays[s.Tools[i].Name]
			}
			return activity.Project(s)
		}, Clean: activity.Clean, Summary: activity.Summary},
		BrowserReport: browserreportops.Operations{
			FromLog: browserreportops.FromLog,
			Parse:   browserreportops.Parse,
		},
		Delegation: delegationops.Operations{
			PrepareChild:  delegation.Policy{}.Prepare,
			BrowserOwner:  delegation.BrowserOwner,
			BrowserReturn: delegation.BrowserReturn,
		},
		NewPublication: publication.New,
		Feed: feedops.Operations{
			Schedule:            feed.SchedulePolicy(),
			ResolveIcon:         feed.ResolveIcon,
			AppendMemory:        feed.AppendMemory,
			CurrentDraftContext: feed.CurrentDraftContext,
			NewEdition:          feed.NewEdition,
			ParseDraft:          feed.ParseDraft,
			ParsePublication:    feed.ParsePublication,
		},
		Ideas: ideasops.Operations{
			Daily:             ideas.DailyDecision,
			ResolveIcon:       ideas.ResolveIcon,
			Build:             ideas.Build,
			Capabilities:      ideas.Capabilities,
			CheckReview:       ideas.CheckReview,
			Get:               ideas.Get,
			List:              ideas.List,
			RankCatalog:       ideas.RankCatalog,
			PrepareBuild:      ideas.PrepareBuild,
			ValidateProposals: ideas.ValidateProposals,
		},
		Process: processops.Operations{
			ModelExecReply:     process.ModelExecReply,
			ToolReply:          process.ToolReply,
			VerifyControlReply: process.VerifyControlReply,
		},
		Schedules: schedulesops.Operations{
			Kind:          schedules.Kind,
			Normalize:     schedules.Normalize,
			RecoveryDelay: schedules.RecoveryDelay,
		},
		Apps: appsops.Operations{
			MatchIcon:           appsapi.MatchIcon,
			ValidIcon:           icons.Valid,
			ValidatePageScripts: programs.ValidatePageScripts,
		},
		Programs: programsops.Operations{
			Evaluate:      programs.Evaluate,
			InspectSource: programs.InspectSource,
		},
		Prompts: promptdata.Operations{Validate: prompt.ValidateSnapshot, Restore: prompt.Restore, Resolve: promptdata.Resolve},
	}
}
