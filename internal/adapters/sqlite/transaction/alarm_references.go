package transaction

import (
	"context"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
)

// One command per (alarm, revision) survives tool retries. Read only the
// current revision, in creation order, in the message's write transaction.
// Once the expected fire time passes, the device must verify the alarm again.
func alarmReferences(ctx context.Context, tx *common.Tx, session, work string) ([]chatdata.Card, error) {
	rows, err := tx.QueryContext(ctx, `SELECT a.alarm_id,a.title,a.schedule_json,c.expected_fire_at
		FROM active_alarm_commands c JOIN alarms a USING(alarm_id,revision)
		WHERE c.session_id=?1 AND c.work_id=?2 AND c.kind='create' AND c.status='scheduled'
			AND (c.expected_fire_at IS NULL OR c.expected_fire_at>utc_now())
		ORDER BY c.rowid LIMIT ?3`, session, work, chatdata.MaxMessageCards)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (chatdata.Card, error) {
		ref := chatdata.Card{Kind: "alarm", AlarmReference: &chatdata.AlarmReference{}}
		err := row.Scan(&ref.ID, &ref.Title, common.JsonInto(&ref.Schedule), common.TimeInto(&ref.ExpectedFireAt))
		return ref, err
	})
}
