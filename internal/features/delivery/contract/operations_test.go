package contract

import (
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"testing"
	"time"
)

func TestOvernightQuietAndReminderCatchup(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	settings := workdata.Settings{TimeZone: "UTC", QuietFrom: "22:00", QuietTo: "07:00"}
	if !Quiet(settings, now) || Quiet(settings, now.Add(7*time.Hour)) {
		t.Fatal("quiet hours")
	}
	due := now.Add(-5 * time.Minute)
	p := PendingDelivery{Raw: []byte(`{"sessionId":"s","text":"提醒","expiresAt":"2026-01-01T23:55:00Z"}`), ReminderDue: &due, TaskTimeZone: "UTC"}
	item, reason := p.Prepare(now)
	if reason != "" || item.Text != "提醒\n\n⏰ 2025-12-31 23:55 UTC" || item.ExpiresAt == nil || !item.ExpiresAt.Equal(due.Add(24*time.Hour)) {
		t.Fatal(item, reason)
	}
}
