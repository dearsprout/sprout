package contract

import (
	"time"
)

// Edition is the frozen calendar reference for all seats in one run.
type Edition struct {
	Daypart    string    `json:"daypart"`
	ReadingDay string    `json:"reading_day"`
	TimeZone   string    `json:"time_zone"`
	UTCOffset  string    `json:"utc_offset"`
	Weekday    string    `json:"weekday"`
	At         time.Time `json:"at"`
}
