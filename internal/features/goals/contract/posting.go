package contract

import (
	"reflect"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func MaintenanceEvolution(before, after Goal) bool {
	if after.Revision != before.Revision+1 {
		return false
	}
	validStatus := func(s string) bool {
		return s == Active || s == Paused || s == Completed || s == Archived
	}
	if !validStatus(before.Status) || !validStatus(after.Status) {
		return false
	}
	before.Summary, after.Summary = "", ""
	before.AttentionKind, after.AttentionKind = "", ""
	before.FollowUpAt, after.FollowUpAt = nil, nil
	before.NextDueAt, after.NextDueAt = nil, nil
	before.Status, after.Status = "", ""
	before.Revision, after.Revision = 0, 0
	before.UpdatedAt, after.UpdatedAt = nil, nil
	before.LastEventAt, after.LastEventAt = nil, nil
	return reflect.DeepEqual(before, after)
}

func (op Posting) ValidateForSession(sid string) error {
	g := op.After
	if g.SourceSessionID != sid || g.ID != op.Before.ID || g.Source != op.Before.Source {
		return recorderr.ErrInvalid
	}
	if g.Source == UserGoal && (!op.Reviewed || len(op.Activities) > 0) {
		return recorderr.ErrInvalid
	}
	if len(op.Activities) == 0 && g.Status != op.Before.Status {
		return recorderr.ErrInvalid
	}
	if op.Before.Revision == 0 {
		if g.Source != AssistantTracking || len(op.Activities) == 0 || !ValidTrackingKey(g.TrackingKey) || g.ID != TrackingID(g.TrackingKey) {
			return recorderr.ErrInvalid
		}
	}
	return nil
}

func (op Posting) Reconcile(before Goal) Goal {
	g := op.After
	if before.Source == UserGoal {
		g.Status = before.Status
		g.AttentionKind = before.AttentionKind
		g.NextDueAt = before.NextDueAt
		g.FollowUpAt = before.FollowUpAt
	}
	return g
}

func (op Posting) Unchanged(before, g Goal) bool {
	return len(op.Activities) == 0 && g.Status == before.Status && g.Summary == before.Summary && g.AttentionKind == before.AttentionKind && reflect.DeepEqual(g.NextDueAt, before.NextDueAt) && reflect.DeepEqual(g.FollowUpAt, before.FollowUpAt)
}
