package feed

import (
	"context"
	"fmt"
	"time"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const visitInterval = time.Hour

func Check(models func() []string, admit func(context.Context, []string) error) job.Check {
	return job.Check{Name: "feed", Interval: time.Second, Timeout: 3 * time.Second, Run: func(ctx context.Context, _ time.Time) error { return admit(ctx, models()) }}
}

func SchedulePolicy() feeddata.SchedulePolicy {
	return feeddata.SchedulePolicy{Candidate: feedCandidate, Lane: slotLane, Plan: PlanSlot, Visit: VisitDecision, ActivityWindow: 7 * 24 * time.Hour, Cooldown: 55 * time.Minute, VisitInterval: visitInterval}
}

func feedCandidate(s feeddata.Schedule, at time.Time) (*feeddata.ScheduleCandidate, error) {
	c, err := s.DueCandidate(at)
	if err == nil && c == nil {
		c, err = s.EarlyCandidate(at)
	}
	if c != nil && s.Revision > 0 && c.OpensAt.Before(s.UpdatedAt.Truncate(time.Minute)) {
		c = nil
	}
	return c, err
}

func slotLane(f feeddata.SlotFacts) (string, string, error) {
	c, controls := f.Candidate, f.Controls
	switch {
	case f.Used:
		return "", "slot_used", nil
	case controls.Disabled || controls.Holdout:
		return "", "operator_paused", nil
	case f.Schedule.Policy == feeddata.ScheduleSystem:
		if f.Unresolved {
			return "", "activity_unresolved", nil
		}
		lane, reason := EvaluateSystemSlot(*c, f.Signals, controls)
		return lane, reason, nil
	case c.Lane == feeddata.LaneEdition && controls.EditionsPaused || c.Lane != feeddata.LaneEdition && controls.ShortsPaused:
		return "", "lane_paused", nil
	case c.Lane == feeddata.LaneEdition:
		return c.Lane, "", nil
	case f.Schedule.Policy != feeddata.ScheduleActivity:
		return "", "", recorderr.ErrInvalid
	case c.Hour < 7 || c.Hour > 22:
		return "", "quiet_hours", nil
	case !f.Signals.Customized:
		return "", "cold_start", nil
	case f.Recent:
		return "", "cooldown", nil
	case f.ActivityDays >= 3 && f.Pulses < feeddata.MaxDailyPulses, f.ActivityDays > 0 && f.Pulses == 0:
		return feeddata.LanePulse, "", nil
	case f.ActivityDays == 0 && c.After == 2 && f.Wires == 0:
		return feeddata.LaneWire, "", nil
	default:
		return "", "activity_budget", nil
	}
}

// A terminal or early slot must not consume a pending edit. Only a main
// edition can interrupt a visit, and only system timing can stop a running one.
func PlanSlot(f feeddata.ScheduleFacts, at time.Time) (feeddata.SlotPlan, error) {
	var plan feeddata.SlotPlan
	plan.Next = at.Add(time.Second)
	if f.Controls.Disabled {
		plan.Reason = "operator_paused"
		return plan, nil
	}
	if c := f.Candidate; c != nil {
		lane, reason, err := slotLane(f.SlotFacts)
		if err != nil {
			return plan, err
		}
		plan.Lane = lane
		if f.Active && f.Models && lane == feeddata.LaneEdition && f.VisitID != "" &&
			(f.Schedule.Policy == feeddata.ScheduleSystem || f.Schedule.Policy == feeddata.ScheduleActivity && f.VisitState == "queued") {
			plan.CancelID = f.VisitID
			f.Active = false
		}
		switch {
		case reason == "slot_used" || c.Early && reason != "":
			plan.Reason = reason
		case reason != "":
			plan.Lane, plan.WaitReason = c.Lane, reason
		case !f.Models:
			plan.WaitReason = "model_unavailable"
		case f.Active || f.Brief && lane != feeddata.LaneEdition:
			plan.WaitReason = "higher_priority_work"
		default:
			plan.Trigger, plan.Slot = feeddata.TriggerScheduled, c.Slot
			if lane != c.Lane {
				plan.Slot = fmt.Sprintf("%s:%s@%s#%02d", lane, c.LocalDay, f.Schedule.TimeZone, c.Hour)
			}
			plan.ConsumeBrief = lane == feeddata.LaneEdition
		}
	}
	if plan.Trigger == "" && !f.Active && f.Brief && f.Models {
		plan.Trigger, plan.ConsumeBrief = feeddata.TriggerBriefChanged, true
	}
	plan.Admit = plan.Trigger != ""
	switch {
	case plan.Admit:
		plan.Reason = plan.Trigger
	case plan.WaitReason != "":
		plan.Reason = plan.WaitReason
	case plan.Reason == "":
		plan.Reason = "no_slot"
	}
	return plan, nil
}

func VisitDecision(f feeddata.VisitFacts, now time.Time) job.Decision {
	d := job.Decision{}
	switch {
	case f.Controls.Disabled || f.Controls.Holdout || f.Controls.ShortsPaused:
		d.Reason = "operator_paused"
	case !f.Models:
		d.Reason = "model_unavailable"
	case f.Brief:
		d.Reason = "brief_pending"
	case f.System && f.Signals.MainReplying:
		d.Reason = "main_chat_in_progress"
	case !f.System && !f.Signals.Customized:
		d.Reason = "brief_not_customized"
	case f.Active:
		d.Reason = "already_in_progress"
	case f.Used:
		d.Reason = "visit_slot_used"
	case f.Recent:
		d.Reason = "recent_generation"
	case f.Next != nil && f.Next.Before(now.Add(visitInterval)):
		d.Reason, d.Next = "scheduled_soon", *f.Next
	default:
		d.Admit, d.Reason = true, feeddata.TriggerVisit
	}
	return d
}

func families(signals feeddata.SystemSignals) int {
	count := 0
	for _, present := range []bool{signals.Main5d, signals.Read7d, signals.ActiveGoal} {
		if present {
			count++
		}
	}
	return count
}

func EvaluateSystemSlot(candidate feeddata.ScheduleCandidate, signals feeddata.SystemSignals, controls feeddata.SystemControls) (string, string) {
	if controls.Holdout {
		return "", "long_term_holdout"
	}
	if !signals.HasPost && signals.MainReplying {
		return "", "cold_start_chat_reply_in_progress"
	}
	if candidate.Early && (signals.HasPost || families(signals) < 2) {
		return "", "phase_pending"
	}
	if signals.HasPost && !signals.Read7d {
		day, err := time.Parse(time.DateOnly, candidate.LocalDay)
		if err != nil || day.Unix()/86400%2 != 0 {
			return "", "quiet_alternate_day"
		}
	}
	lane := candidate.Lane
	switch {
	case lane == feeddata.LaneEdition && controls.ProviderBusy:
		lane = feeddata.LanePulse
	case lane == feeddata.LaneEdition:
		if controls.EditionsPaused {
			return "", "edition_disabled"
		}
		return lane, ""
	case !signals.HasPost && !candidate.Early, signals.Main72h, signals.Read48h && signals.Engaged5d:
		lane = feeddata.LanePulse
	case candidate.After == 2 && !signals.Read7d:
		lane = feeddata.LaneWire
	default:
		return "", "activity_tier_hold"
	}
	if controls.ShortsPaused {
		return "", "non_edition_disabled"
	}
	return lane, ""
}
