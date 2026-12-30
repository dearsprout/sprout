package policy

import (
	"context"
	"errors"
	contract "github.com/dearsprout/sprout/internal/security/review"
)

func failureCode(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var e *contract.Error
	if errors.As(err, &e) {
		return e.Purpose + ":" + e.Reason
	}
	return "failed"
}
