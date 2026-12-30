package proactivity

import (
	"time"

	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
)

func ModelFailureReasons() []string {
	return []string{data.PreparationExhausted, retry.QuotaExhausted, retry.RetryAfterExceeded}
}

// UnfinishedReasons mark rounds whose facts were never judged. Changed evidence
// starts over on the normal interval; only model failures also back off.
func UnfinishedReasons() []string {
	return append(ModelFailureReasons(), data.EvidenceChanged, data.ContextChanged)
}

const MinimumInterval = 30 * time.Minute

// Normalize against the frozen check time so a restart never moves the fallback.
func NextCheck(checked time.Time, value string) time.Time {
	at, err := time.Parse(time.RFC3339, value)
	if err != nil || !at.After(checked) {
		return checked.Add(12 * time.Hour)
	}
	if earliest := checked.Add(MinimumInterval); at.Before(earliest) {
		return earliest
	}
	if latest := checked.Add(7 * 24 * time.Hour); at.After(latest) {
		return latest
	}
	return at
}
