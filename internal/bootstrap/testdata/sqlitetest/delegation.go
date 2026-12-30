package sqlitetest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	activitystore "github.com/dearsprout/sprout/internal/adapters/sqlite/activity"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	workstore "github.com/dearsprout/sprout/internal/adapters/sqlite/work"
	"github.com/dearsprout/sprout/internal/features/delegation"
	multiagent "github.com/dearsprout/sprout/internal/features/delegation/coordinator"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func ClaimDelegationFixture(t *testing.T, s *sqlite.Store, ctx context.Context, id string) workdata.Work {
	t.Helper()
	// Claim is instance-wide. A scoped test priority keeps an unrelated fixture idle.
	_, err := s.Pool.ExecContext(ctx, "UPDATE work_items SET priority=2147483647 WHERE work_id=?1", id)
	Require(t, err)
	work, err := s.Claim(ctx, recorderr.NewID(), time.Minute)
	Require(t, err)
	if work.ID != id {
		t.Fatalf("claimed %s instead of %s", work.ID, id)
	}
	return work
}

func ExpireDelegationLease(t *testing.T, s *sqlite.Store, ctx context.Context, id string) {
	t.Helper()
	_, err := s.Pool.ExecContext(ctx, "UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE work_id=?1", id)
	Require(t, err)
}

func AssertDelegationCount(t *testing.T, s *sqlite.Store, ctx context.Context, parent string, want int) workdata.Work {
	t.Helper()
	rows, err := s.Pool.QueryContext(ctx, transaction.WorkSelect+" WHERE w.parent_work_id=?1 AND w.kind='chat'", parent)
	Require(t, err)
	defer rows.Close()
	var last workdata.Work
	count := 0
	for rows.Next() {
		last, err = workstore.ReadWork(rows)
		Require(t, err)
		count++
	}
	Require(t, rows.Err())
	if count != want {
		t.Fatalf("parent %s has %d continuations, want %d", parent, count, want)
	}
	return last
}

func SubmitDelegation(s *sqlite.Store, ctx context.Context, parent workdata.Work, input workdata.Submission) (workdata.Work, error) {
	return (multiagent.Coordinator{Store: s, Policy: delegation.Policy{}}).Spawn(ctx, parent, input)
}

func DelegationInput(s *sqlite.Store, ctx context.Context, parent workdata.Work, id, request, text string) (workdata.Work, error) {
	return s.SendDelegatedInput(ctx, parent, id, request, text, (delegation.Policy{}).InputPolicy())
}

func RecoverDelegation(s *sqlite.Store, ctx context.Context, parent workdata.Work, request, id, text string) (workdata.Work, bool, error) {
	return s.RecoverDelegatedInput(ctx, parent, request, id, text, (delegation.Policy{}).InputAllowed)
}

func CancelDelegation(s *sqlite.Store, ctx context.Context, parent workdata.Work, id string) error {
	return (multiagent.Coordinator{Store: s, Policy: delegation.Policy{}}).Close(ctx, parent, id)
}

func ParkDelegation(s *sqlite.Store, ctx context.Context, parent workdata.Work, cp json.RawMessage) (bool, error) {
	if err := CommitFixture(s, ctx, parent, cp); err != nil {
		return false, err
	}
	return (multiagent.Coordinator{Store: s, Policy: delegation.Policy{}}).Park(ctx, parent, Turn(cp))
}

func BrowserInput(s *sqlite.Store, ctx context.Context, parent workdata.Work, window, request, text string) (workdata.Work, error) {
	return s.SendBrowserInput(ctx, parent, window, request, text, delegation.BrowserInputPolicy())
}

func RecoverBrowser(s *sqlite.Store, ctx context.Context, parent workdata.Work, request, window, text string) (workdata.Work, bool, error) {
	return s.RecoverBrowserInput(ctx, parent, request, window, text, delegation.CheckBrowserOwner)
}

func ProjectCancellationActivity(t *testing.T, s *sqlite.Store, ctx context.Context, id string) {
	t.Helper()
	Require(t, s.Write(ctx, func(tx *common.Tx) error {
		snapshot, err := activitystore.ReadActivitySource(ctx, tx, id)
		if err != nil {
			return err
		}
		return activitystore.ProjectActivity(ctx, tx, snapshot)
	}))
}
