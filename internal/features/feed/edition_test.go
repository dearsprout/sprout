package feed

import (
	"testing"
	"time"
)

func TestEditionFreezesLocalReadingDayAndOffset(t *testing.T) {
	at := time.Date(2026, 12, 6, 1, 30, 0, 0, time.UTC)
	e, err := NewEdition(at, "America/Los_Angeles")
	if err != nil || e.LocalTime != "17:30" || e.ReadingDay != "2026-12-05" || e.UTCOffset != "-08:00" || e.Weekday != "Saturday" {
		t.Fatal(e, err)
	}
	summer, err := NewEdition(time.Date(2026, 7, 6, 1, 30, 0, 0, time.UTC), e.TimeZone)
	if err != nil || summer.UTCOffset != "-07:00" {
		t.Fatal(summer, err)
	}
	if _, err := NewEdition(at, "invalid/zone"); err == nil {
		t.Fatal("invalid timezone accepted")
	}
}
