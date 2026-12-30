package ideas

import (
	"testing"
	"time"

	data "github.com/dearsprout/sprout/internal/features/ideas/contract"
)

func TestDailyDecisionAcrossCalendarChanges(t *testing.T) {
	for _, zone := range []string{"Asia/Shanghai", "America/New_York", "UTC"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		for _, date := range []string{"2026-03-07", "2026-10-31"} {
			day, _ := time.ParseInLocation(time.DateOnly, date, loc)
			morning := day.AddDate(0, 0, 1)
			morning = time.Date(morning.Year(), morning.Month(), morning.Day(), 7, 0, 0, 0, loc)
			f := data.ScheduleFacts{LastDay: date, Pending: true}
			if d := DailyDecision(f, day.Add(22*time.Hour)); d.Admit || !d.Next.Equal(morning) {
				t.Fatal(zone, d)
			}
			if DailyDecision(f, morning.Add(-time.Second)).Admit || !DailyDecision(f, morning).Admit || DailyDecision(data.ScheduleFacts{}, morning).Admit {
				t.Fatal(zone, date)
			}
		}
	}
}
