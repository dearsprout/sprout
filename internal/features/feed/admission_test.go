package feed

import (
	data "github.com/dearsprout/sprout/internal/features/feed/contract"
	"testing"
	"time"
)

func TestSchedulePriorityAndBudgets(t *testing.T) {
	at := time.Now()
	c := data.ScheduleCandidate{Lane: data.LanePulse, Hour: 7, Slot: "pulse"}
	f := data.ScheduleFacts{Models: true, SlotFacts: data.SlotFacts{Candidate: &c, Schedule: data.Schedule{Policy: data.ScheduleActivity}, ActivityDays: 3, Signals: data.SystemSignals{Customized: true}}}
	check := func(trigger, reason string) {
		t.Helper()
		d, err := PlanSlot(f, at)
		if err != nil || d.Trigger != trigger || d.WaitReason != reason || d.Next.IsZero() {
			t.Fatal(d, err)
		}
	}
	check(data.TriggerScheduled, "")
	f.Pulses = data.MaxDailyPulses
	check("", "activity_budget")
	f.Pulses = 0
	c.Hour = 6
	check("", "quiet_hours")
	c.Hour = 22
	f.Brief = true
	check(data.TriggerBriefChanged, "higher_priority_work")
	c.Lane = data.LaneEdition
	f.Active, f.VisitID, f.VisitState = true, "visit", "running"
	check("", "higher_priority_work")
	f.VisitState = "queued"
	d, err := PlanSlot(f, at)
	if err != nil || !d.ConsumeBrief || d.CancelID != "visit" || !d.Admit {
		t.Fatal(d, err)
	}
}
