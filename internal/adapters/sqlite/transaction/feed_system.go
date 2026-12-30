package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
)

func WriteFeedSchedule(ctx context.Context, tx *common.Tx, schedule feeddata.Schedule) (feeddata.Schedule, error) {
	revision, err := AppendFeedEvent(ctx, tx, "schedule_changed", "", "")
	if err != nil {
		return feeddata.Schedule{}, err
	}
	return ReadFeedSchedule(tx.QueryRowContext(ctx, `UPDATE feed_schedule SET
		is_enabled=?1,local_time=?2,time_zone=?3,revision=?4,policy=?5,is_edition_notification_enabled=?6,updated_at=utc_now() WHERE singleton
		RETURNING `+FeedScheduleFields, schedule.Enabled, schedule.Time, schedule.TimeZone, revision, schedule.Policy, schedule.NotifyEdition))
}
