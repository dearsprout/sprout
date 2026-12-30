package transaction

import (
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	usercontextdata "github.com/dearsprout/sprout/internal/features/usercontext/contract"
)

const UserTimeZoneQuery = `SELECT time_zone,revision,updated_at FROM user_settings WHERE singleton`

func ReadUserTimeZone(row common.Scanner) (usercontextdata.TimeZone, error) {
	var value usercontextdata.TimeZone
	err := row.Scan(&value.TimeZone, &value.Revision, common.TimeInto(&value.UpdatedAt))
	value.Source = "device"
	if value.Revision == 0 {
		value.Source = "default"
	}
	return value, err
}
