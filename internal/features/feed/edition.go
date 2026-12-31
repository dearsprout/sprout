package feed

import (
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"time"
)

func NewEdition(at time.Time, zone string) (feeddata.Edition, error) {
	location, err := time.LoadLocation(zone)
	if err != nil {
		return feeddata.Edition{}, err
	}
	local := at.In(location)
	part := "morning"
	switch h := local.Hour(); {
	case h < 5 || h >= 22:
		part = "night"
	case h >= 18:
		part = "evening"
	case h >= 12:
		part = "afternoon"
	}
	return feeddata.Edition{LocalTime: local.Format("15:04"), Daypart: part, ReadingDay: local.Format(time.DateOnly), TimeZone: zone, UTCOffset: local.Format("-07:00"), Weekday: local.Weekday().String(), At: at.UTC()}, nil
}
