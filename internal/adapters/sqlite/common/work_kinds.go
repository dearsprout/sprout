package common

import (
	"fmt"
	"strings"

	work "github.com/dearsprout/sprout/internal/features/work/contract"
)

// These fragments are built once, exclusively from the compiled catalog.
// No request or database value can supply SQL.
func kindList(include func(work.WorkMetadata) bool) string {
	var names []string
	for m := range work.Kinds() {
		if include(m) {
			names = append(names, quoteKind(m.Stored))
		}
	}
	return "(" + strings.Join(names, ",") + ")"
}

func quoteKind(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

var (
	ChatKinds             = kindList(func(m work.WorkMetadata) bool { return m.Chat })
	SingleLaneKinds       = kindList(func(m work.WorkMetadata) bool { return m.SingleLane })
	FeedControlledKinds   = kindList(func(m work.WorkMetadata) bool { return m.FeedControlled })
	HiddenKinds           = kindList(func(m work.WorkMetadata) bool { return m.Hidden })
	ObservationKinds      = kindList(func(m work.WorkMetadata) bool { return m.Observation })
	ProactivityBlockers   = kindList(func(m work.WorkMetadata) bool { return m.BlocksProactivity })
	SessionReviewBlockers = kindList(func(m work.WorkMetadata) bool { return m.BlocksSessionReview })
	ActivityKinds         = kindList(func(m work.WorkMetadata) bool { return m.Activity })
	DelegationRecipients  = kindList(work.WorkMetadata.DelegationRecipient)
	ClaimOrder            = func() string {
		var sql strings.Builder
		sql.WriteString("CASE w.kind")
		for m := range work.Kinds() {
			if m.ClaimOrder != 0 {
				fmt.Fprintf(&sql, " WHEN %s THEN %d", quoteKind(m.Stored), m.ClaimOrder)
			}
		}
		sql.WriteString(" ELSE 0 END")
		return sql.String()
	}()
)
