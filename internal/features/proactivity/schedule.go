package proactivity

import (
	"context"
	"slices"
	"strings"
	"time"

	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

func Check(models func() []string, admit func(context.Context, []string, time.Time) error) job.Check {
	return job.Check{Name: data.WorkKind, Interval: time.Minute, Timeout: 3 * time.Second, Run: func(ctx context.Context, now time.Time) error { return admit(ctx, models(), now) }}
}

// AutomaticGate limits the cost of shared automatic work, including retries.
func AutomaticGate(f data.ScheduleFacts, now time.Time) job.Decision {
	if f.Busy {
		return job.Decision{Reason: "busy"}
	}
	next, reason := f.LastCheck.Add(MinimumInterval), "interval"
	retry := job.Backoff{Initial: 30 * time.Minute, Limit: 6 * time.Hour}
	if at := retry.Restore(f.LastFailure, f.Failures); at.After(next) {
		next, reason = at, "model_backoff"
	}
	if next.After(now) {
		return job.Decision{Reason: reason, Next: next}
	}
	return job.Decision{Admit: true, Reason: "available"}
}

func Observe(f data.ObservationFacts, now time.Time) data.ObservationDecision {
	p, prior := f.Current, f.Previous
	var d data.ObservationDecision
	if p.Trigger == nil || p.UserContext != nil && p.UserContext.Unavailable {
		d.Reason = "context_unavailable"
		return d
	}
	for _, m := range p.Messages {
		if at := m.At.Add(15 * time.Minute); at.After(d.Next) {
			d.Next = at
		}
	}
	if now.Before(d.Next) {
		d.Reason = "recent_message"
		return d
	}
	hasMemory := p.UserContext != nil && strings.TrimSpace(p.UserContext.Memory) != ""
	if p.Trigger.UserSeq == 0 && !hasMemory && len(p.Apps) == 0 && p.FollowupGuidance == "" && len(p.ConnectorSources) == 0 && p.Trigger.Goals == data.Digest([]string{"[]", "[]"}) && len(p.IdeaFeedback) == 0 {
		d.Reason = "no_evidence"
		return d
	}
	change := triggerReason(p, prior, f.Verified, now)
	d.Changed = change != "" || f.Retry && prior.NewFacts
	next := NextCheck(f.LastCheck, f.NextCheckAt)
	d.Due = !now.Before(next)
	switch {
	case prior.Trigger == nil:
		d.Reason, d.Due = "initial", true
	case p.FollowupGuidance != prior.FollowupGuidance || p.QuietFrom != prior.QuietFrom || p.QuietTo != prior.QuietTo || p.QuietTimeZone != prior.QuietTimeZone || p.ResearchEpoch != prior.ResearchEpoch || prior.TimeZone != "" && prior.TimeZone != p.TimeZone:
		d.Reason, d.Due = "preferences_changed", true
	case f.Retry:
		d.Reason, d.Due = "unfinished_retry", true
	case d.Due:
		d.Reason = "scheduled"
	case d.Changed:
		// Batch conversation bursts without postponing an earlier model appointment.
		if early := f.LastCheck.Add(3 * time.Hour); early.Before(next) {
			next = early
		}
		if now.Before(next) {
			d.Reason, d.Next = "waiting_for_changes", next
			return d
		}
		d.Reason = change
	default:
		d.Reason, d.Next, d.CanCatchUp = "scheduled", next, true
		return d
	}
	d.Admit, d.Next = true, time.Time{}
	return d
}

func triggerReason(p, prior data.Packet, verified map[string]time.Time, now time.Time) string {
	var evaluated []string
	if prior.Evaluation != nil {
		evaluated = prior.Evaluation.Sources
	}
	if resolution := prior.ConnectorResolution; resolution != nil {
		for _, source := range p.ConnectorSources {
			watermark, at := resolution.UnavailableVerifiedAt[source.ID], verified[source.ID]
			if !watermark.IsZero() && !slices.Contains(evaluated, source.ID) && at.After(watermark) && !at.After(now) {
				return "source_recovered"
			}
		}
	}
	old := prior.Trigger
	switch {
	case old == nil:
		return "initial"
	case p.Trigger.UserSeq > old.UserSeq:
		return "new_message"
	case p.Trigger.Apps != old.Apps:
		return "app_changed"
	case p.Trigger.Goals != old.Goals:
		return "goal_changed"
	case p.Trigger.Memory != old.Memory:
		return "memory_changed"
	case p.Trigger.Feedback != old.Feedback:
		return "feedback_changed"
	}
	for _, source := range p.ConnectorSources {
		if slices.Contains(evaluated, source.ID) || prior.ConnectorResolution != nil && slices.Contains(prior.ConnectorResolution.ObservedSourceIDs, source.ID) {
			continue
		}
		if !slices.ContainsFunc(prior.ConnectorSources, func(s data.ConnectorSource) bool { return s.ID == source.ID }) {
			return "connector_fact"
		}
	}
	return ""
}

// Re-evaluate the reduced connector set after permission checks. A pending
// daily pass can still use unchanged local evidence.
func AlreadyEvaluated(p data.Packet, pendingDaily bool) bool {
	if p.CheckDue || pendingDaily || p.Evaluation == nil || p.Evaluation.Core != data.Digest(p.Trigger) {
		return false
	}
	for _, source := range p.ConnectorSources {
		if !slices.Contains(p.Evaluation.Sources, source.ID) {
			return false
		}
	}
	return true
}
