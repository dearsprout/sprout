package chat

import (
	"context"
	"fmt"
	"time"

	user "github.com/dearsprout/sprout/internal/features/usercontext/contract"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
)

type timeZoneReader interface {
	UserTimeZone(context.Context) (user.TimeZone, error)
}

func localClock(store any) prompt.Dynamic {
	return func(ctx context.Context, _ prompt.RenderInput) (string, error) {
		var zone user.TimeZone
		if reader, ok := store.(timeZoneReader); ok {
			current, err := reader.UserTimeZone(ctx)
			if err == nil {
				zone = current
			}
		}
		return localTime(zone, time.Now()), ctx.Err()
	}
}

func localTime(zone user.TimeZone, now time.Time) string {
	const unknown = "用户时区未知"
	if zone.Revision == 0 || zone.TimeZone == "" || zone.TimeZone == "Local" {
		return unknown
	}
	loc, err := time.LoadLocation(zone.TimeZone)
	if err != nil {
		return unknown
	}
	local := now.In(loc)
	day := [...]string{"日", "一", "二", "三", "四", "五", "六"}[local.Weekday()]
	return fmt.Sprintf("用户当地时间 %s 星期%s %s，时区 %s", local.Format(time.DateOnly), day, local.Format(time.TimeOnly), zone.TimeZone)
}
