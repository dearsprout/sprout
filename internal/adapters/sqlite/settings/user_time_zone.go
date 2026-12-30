package settings

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	usercontextdata "github.com/dearsprout/sprout/internal/features/usercontext/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *SettingsStore) UserTimeZone(ctx context.Context) (usercontextdata.TimeZone, error) {
	return transaction.ReadUserTimeZone(s.Pool.QueryRowContext(ctx, transaction.UserTimeZoneQuery))
}

// SetUserTimeZone commits the context and system Feed projection atomically.
// Existing runs, frozen reading views and explicit task zones keep their values.
func (s *SettingsStore) SetUserTimeZone(ctx context.Context, zone string, revision int64) (usercontextdata.TimeZone, error) {
	if err := usercontextdata.ValidateTimeZone(zone); err != nil || revision < 0 {
		return usercontextdata.TimeZone{}, recorderr.ErrInvalid
	}
	var result usercontextdata.TimeZone
	err := s.Write(ctx, func(tx *common.Tx) error {
		current, err := transaction.ReadUserTimeZone(tx.QueryRowContext(ctx, transaction.UserTimeZoneQuery))
		if err != nil {
			return err
		}
		result = current
		if revision != current.Revision {
			return recorderr.ErrConflict
		}
		if current.TimeZone == zone && current.Source == "device" {
			return nil
		}
		result, err = transaction.ReadUserTimeZone(tx.QueryRowContext(ctx, `UPDATE user_settings SET time_zone=?1,revision=revision+1,updated_at=utc_now() WHERE singleton RETURNING time_zone,revision,updated_at`, zone))
		if err != nil {
			return err
		}
		schedule, err := transaction.ReadFeedSchedule(tx.QueryRowContext(ctx, transaction.FeedScheduleQuery))
		if err != nil {
			return err
		}
		if schedule.Policy != feeddata.ScheduleSystem || schedule.TimeZone == zone {
			return nil
		}
		// Waiting old-zone windows must not be resumed after the local day changes.
		if _, err = tx.ExecContext(ctx, `UPDATE feed_schedule_slots SET status='expired',reason='time_zone_changed',updated_at=utc_now() WHERE status='waiting'`); err != nil {
			return err
		}
		schedule.TimeZone = zone
		_, err = transaction.WriteFeedSchedule(ctx, tx, schedule)
		return err
	})
	return result, err
}
