package transaction

import (
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
)

const FeedScheduleFields = `is_edition_notification_enabled,is_enabled,local_time,time_zone,revision,updated_at,policy,
	COALESCE((SELECT session_id FROM active_session_settings WHERE is_primary LIMIT 1),'')`

const FeedScheduleQuery = `SELECT ` + FeedScheduleFields + ` FROM feed_schedule WHERE singleton`

func ReadFeedSchedule(row common.Scanner) (feeddata.Schedule, error) {
	var schedule feeddata.Schedule
	err := row.Scan(&schedule.NotifyEdition, &schedule.Enabled, &schedule.Time, &schedule.TimeZone, &schedule.Revision, common.TimeInto(&schedule.UpdatedAt), &schedule.Policy, &schedule.PhaseSeed)
	schedule.UpdatedAt = schedule.UpdatedAt.UTC()
	return schedule, err
}

const FeedPrimaryQuery = `SELECT session_id FROM active_session_settings
 JOIN active_sessions USING(session_id) WHERE is_primary AND archived_at IS NULL`
