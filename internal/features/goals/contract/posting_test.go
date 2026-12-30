package contract

import "testing"

func TestUserGoalRetainsStatusDuringReview(t *testing.T) {
	before := Goal{ID: "g", SourceSessionID: "s", Source: UserGoal, Revision: 2, Status: Active}
	op := Posting{Before: Record{Goal: before}, After: before, Reviewed: true}
	if err := op.ValidateForSession("s"); err != nil {
		t.Fatal(err)
	}
	op.After.Status = Paused
	if op.ValidateForSession("s") == nil || op.Reconcile(before).Status != Active {
		t.Fatal("review may not change user goal status")
	}
}
