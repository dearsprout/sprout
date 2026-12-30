package contract

import (
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"strings"
	"unicode/utf8"
)

// DecisionInput controls card visibility; execution uses its own endpoint.
type DecisionInput struct {
	Decision string `json:"decision"`
}

type FeedbackInput struct {
	Kind   string `json:"feedbackKind"`
	Reason string `json:"reason,omitempty"`
}

func (v FeedbackInput) Normalize() (FeedbackInput, error) {
	if v.Kind != "feedback_up" && v.Kind != "feedback_down" {
		return v, recorderr.ErrInvalid
	}
	if !utf8.ValidString(v.Reason) || strings.ContainsRune(v.Reason, 0) || utf8.RuneCountInString(v.Reason) > 1000 {
		return v, recorderr.ErrInvalid
	}
	v.Reason = strings.Join(strings.Fields(v.Reason), " ")
	return v, nil
}
