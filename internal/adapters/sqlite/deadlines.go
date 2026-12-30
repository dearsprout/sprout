package sqlite

import (
	"context"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
)

// These reads are lower bounds only. Eligibility and claims stay in the
// existing transactions, including quota, approval and revision checks.
func (s *Store) deadline(ctx context.Context, query string) (time.Time, error) {
	var at common.Time
	err := s.Pool.QueryRowContext(ctx, query).Scan(&at)
	return at.Time, err
}

const appDeadlines = `SELECT min(next_run_at) AS due FROM app_schedules WHERE status='active'
 UNION ALL SELECT min(lease_expires_at) FROM app_schedule_runs WHERE status='running'`

func (s *Store) NextAppSchedule(ctx context.Context, _ time.Time) (time.Time, error) {
	return s.deadline(ctx, "SELECT min(due) FROM ("+appDeadlines+")")
}

func (s *Store) NextSchedule(ctx context.Context, _ time.Time) (time.Time, error) {
	return s.deadline(ctx, `SELECT min(due) FROM (`+appDeadlines+`
 UNION ALL SELECT min(next_run_at) FROM jobs WHERE is_enabled
 UNION ALL SELECT min(next_attempt_at) FROM deliveries WHERE status='pending'
 UNION ALL SELECT min(`+transaction.ScheduledRecoveryDeadline+`) FROM `+transaction.ScheduledRecoveryTables+`
 JOIN active_work_items w ON w.work_id=r.request_id
 WHERE w.status='queued' AND w.phase='schedule_recovery' AND r.status='queued')`)
}

func (s *Store) NextWatcher(ctx context.Context, _ time.Time) (time.Time, error) {
	return s.deadline(ctx, `SELECT min(next_run_at) FROM watchers WHERE is_enabled AND trigger_kind='script'`)
}

func (s *Store) NextConnectorCheck(ctx context.Context, now time.Time) (time.Time, error) {
	var pending bool
	err := s.Pool.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM connector_waits)").Scan(&pending)
	if pending {
		return now, err
	}
	return time.Time{}, err
}

func (s *Store) NextNotification(ctx context.Context) (time.Time, error) {
	return s.deadline(ctx, `SELECT min(due) FROM (
 SELECT min(CASE WHEN status='sending' THEN max(next_attempt_at,lease_expires_at) ELSE next_attempt_at END) due
 FROM ios_notifications WHERE status IN ('pending','sending')
 UNION ALL SELECT min(max(next_attempt_at,coalesce(lease_expires_at,next_attempt_at))) FROM web_push_deliveries WHERE NOT is_finished)`)
}
