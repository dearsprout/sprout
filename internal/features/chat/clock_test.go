package chat

import (
	"testing"
	"time"

	user "github.com/dearsprout/sprout/internal/features/usercontext/contract"
)

func TestLocalClock(t *testing.T) {
	instant := time.Date(2026, 12, 27, 16, 2, 3, 0, time.UTC)
	for _, tc := range []struct {
		zone     string
		revision int64
		want     string
	}{
		{"UTC", 0, "用户时区未知"},
		{"Local", 1, "用户时区未知"},
		{"unknown", 1, "用户时区未知"},
		{"UTC", 1, "用户当地时间 2026-12-27 星期日 16:02:03，时区 UTC"},
		{"Asia/Shanghai", 1, "用户当地时间 2026-12-28 星期一 00:02:03，时区 Asia/Shanghai"},
	} {
		if got := localTime(user.TimeZone{TimeZone: tc.zone, Revision: tc.revision}, instant); got != tc.want {
			t.Fatal(got)
		}
	}
}
