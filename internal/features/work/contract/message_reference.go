package contract

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// GoalReference identifies the source goal even when other sessions reuse its ID.
type GoalReference struct {
	SessionID string `json:"sessionId"`
	GoalID    string `json:"goalId"`
}

func (r GoalReference) Valid() bool {
	return validGoalReferenceID(r.SessionID) && validGoalReferenceID(r.GoalID)
}

type GoalIntent string

const GoalIntentAddSubgoal GoalIntent = "add_subgoal"

func (s Submission) HasGoalSubgoalIntent() bool {
	return s.GoalIntent == GoalIntentAddSubgoal && s.KindPolicy().Chat && !s.Scheduled &&
		s.ParentID == "" && s.GoalReference.Valid()
}

func validGoalReferenceID(id string) bool {
	return strings.TrimSpace(id) != "" && utf8.ValidString(id) &&
		utf8.RuneCountInString(id) <= 128 && !strings.ContainsFunc(id, unicode.IsControl)
}
