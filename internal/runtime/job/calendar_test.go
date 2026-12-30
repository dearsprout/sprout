package job

import (
	reference "github.com/robfig/cron/v3"
	"testing"
	"time"
)

func TestLocalCalendar(t *testing.T) {
	for _, s := range []string{"* * * * *", "2,18-38/5 8-20/2 * * mon-fri", "0 0 29 feb *", "0 9 1 * 2", "15 1 * * sun", "30 2 ? mar *", "5/15 23 */2 jan-dec fri", "0 0 31 feb *", "61 * * * *", "* 24 * * *", "0 9 * * 7", "*/0 * * * *", "0 9 * * fri-mon"} {
		for _, zone := range []string{"UTC", "Asia/Shanghai", "America/New_York", "Australia/Lord_Howe"} {
			rule, err := reference.ParseStandard("CRON_TZ=" + zone + " " + s)
			for _, at := range []string{"2024-02-28T00:00:00Z", "2026-03-08T06:45:00Z", "2026-11-01T05:29:19Z", "2026-06-10T03:14:10Z"} {
				start, _ := time.Parse(time.RFC3339, at)
				got, e := NextCron(s, zone, start)
				var want time.Time
				if err == nil {
					want = rule.Next(start)
				}
				if !got.Equal(want) || want.IsZero() != (e != nil) {
					t.Errorf("%q in %s after %v: %v %v, want %v", s, zone, at, got, e, want)
				}
			}
		}
	}
}
