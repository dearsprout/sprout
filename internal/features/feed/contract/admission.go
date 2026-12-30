package contract

import (
	"time"

	"github.com/dearsprout/sprout/internal/runtime/job"
)

type SystemSignals struct {
	HasPost, Customized, Main72h, Main5d, Read48h, Engaged5d, Read7d, ActiveGoal, MainReplying bool
}
type SlotFacts struct {
	Schedule                    Schedule
	Candidate                   *ScheduleCandidate
	Controls                    SystemControls
	Signals                     SystemSignals
	Used, Unresolved, Recent    bool
	ActivityDays, Pulses, Wires int
}
type ScheduleFacts struct {
	SlotFacts
	Models, Brief, Active bool
	VisitID, VisitState   string
}
type SlotPlan struct {
	job.Decision
	Trigger, Lane, Slot, WaitReason, CancelID string
	ConsumeBrief                              bool
}

type VisitFacts struct {
	Controls                                    SystemControls
	Signals                                     SystemSignals
	System, Models, Brief, Active, Used, Recent bool
	Next                                        *time.Time
}
type SchedulePolicy struct {
	Candidate                               func(Schedule, time.Time) (*ScheduleCandidate, error)
	Lane                                    func(SlotFacts) (string, string, error)
	Plan                                    func(ScheduleFacts, time.Time) (SlotPlan, error)
	Visit                                   func(VisitFacts, time.Time) job.Decision
	ActivityWindow, Cooldown, VisitInterval time.Duration
}
