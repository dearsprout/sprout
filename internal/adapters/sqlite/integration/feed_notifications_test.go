package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"github.com/dearsprout/sprout/internal/features/notifications"
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestFeedEditionNotificationIsolationAndSuppression(t *testing.T) {
	for _, scenario := range []string{"edition", "pulse", "empty", "disabled", "quiet", "foreground", "revoked"} {
		t.Run(scenario, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			primary, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			web, capture := webDispatcher(t, s)
			ios, phone := iosDispatcher(t, s)
			run, err := s.SubmitFeedRun(ctx, feeddata.RunRequest{ID: "edition-test", SessionID: primary.ID, Model: "fixture", Instruction: "Write a test edition"})
			sqltest.Require(t, err)
			slot := "edition:2035-01-01:09:00:UTC"
			if scenario == "pulse" {
				slot = "pulse:2035-01-01:10:UTC"
			}
			_, err = s.Pool.ExecContext(ctx, `UPDATE feed_runs SET trigger_kind='scheduled',slot_id=?2 WHERE work_id=?1`, run.ID, slot)
			sqltest.Require(t, err)
			now := time.Now().UTC()
			if scenario == "disabled" {
				_, err = s.Pool.ExecContext(ctx, `UPDATE feed_schedule SET is_edition_notification_enabled=false`)
				sqltest.Require(t, err)
			}
			if scenario == "quiet" {
				sqltest.Require(t, s.SetSettings(ctx, primary.ID, workdata.Settings{TimeZone: "UTC", QuietFrom: now.Add(-time.Hour).Format("15:04"), QuietTo: now.Add(time.Hour).Format("15:04")}))
			}
			if scenario == "foreground" {
				sqltest.Require(t, s.IOSNotificationPresence(ctx, testPhone, true))
			}
			count := 3
			if scenario == "empty" {
				count = 0
			}
			for range 2 {
				sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error { return transaction.EnqueueFeedEdition(ctx, tx, run.ID, count, now) }))
			}
			var total int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM ios_notifications`).Scan(&total))
			expected := 0
			if scenario == "edition" || scenario == "revoked" {
				expected = 1
			}
			if total != expected {
				t.Fatalf("notifications=%d want %d", total, expected)
			}
			// Web subscriptions are independent of an iOS installation's presence.
			wantWeb := scenario == "edition" || scenario == "revoked" || scenario == "foreground"
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM web_push_deliveries`).Scan(&total))
			if total > 1 || (total == 1) != wantWeb {
				t.Fatalf("Web Push count=%d, want delivery=%v", total, wantWeb)
			}
			if scenario == "edition" {
				_, err = s.Pool.ExecContext(ctx, `INSERT INTO feed_posts(post_id,feed_work_id,origin,title,body)
					VALUES('first',?1,'generated','[春天的第一场雨](https://private.example)<think>秘密</think>','文章内容')`, run.ID)
				sqltest.Require(t, err)
			}
			if scenario == "revoked" {
				_, err = s.Pool.ExecContext(ctx, `UPDATE feed_schedule SET is_edition_notification_enabled=false`)
				sqltest.Require(t, err)
			}
			found, err := web.DispatchOne(ctx, now.Add(time.Second))
			sqltest.Require(t, err)
			if found != wantWeb || (len(capture.sent) == 1) != (wantWeb && scenario != "revoked") {
				t.Fatalf("web dispatch found=%v sent=%d", found, len(capture.sent))
			}
			if len(capture.sent) == 1 {
				request := capture.sent[0]
				body := "3 篇"
				if scenario == "edition" {
					body = "春天的第一场雨 · 3 篇"
				}
				if request.TargetKind != "feed" || request.Alert.Title != "今日动态" || request.Alert.Body != body {
					t.Fatal("unexpected daily edition preview")
				}
				target, err := s.WebPushTarget(ctx, "test-browser", request.ID)
				sqltest.Require(t, err)
				if target.TargetKind != "feed" || target.MessageID != "" {
					t.Fatal(target)
				}
			}
			if expected == 0 {
				return
			}
			var id string
			var countQueued int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT notification_id,new_count FROM ios_notifications`).Scan(&id, &countQueued))
			if countQueued != count {
				t.Fatal("incorrect queued edition count")
			}
			target, err := s.IOSNotificationTarget(ctx, testPhone, id)
			sqltest.Require(t, err)
			if target.TargetKind != "feed" || target.MessageID != "" || target.FeedRunID != run.ID {
				t.Fatal(target)
			}
			if _, err = s.IOSNotificationTarget(ctx, recorderr.NewID(), id); err == nil {
				t.Fatal("cross-installation target")
			}
			found, err = ios.DispatchOne(ctx, now.Add(time.Second))
			sqltest.Require(t, err)
			if !found || len(phone.sent) != len(capture.sent) {
				t.Fatal("send-time preference ignored")
			}
			if len(phone.sent) == 1 {
				payload := phone.sent[0].APNSPayload()
				var wire struct {
					APS                                         struct{ Alert notificationsdata.Alert }
					TargetKind, NotificationID, InstallationTag string
				}
				if json.Unmarshal(payload, &wire) != nil || wire.TargetKind != "feed" || wire.NotificationID != id ||
					wire.InstallationTag != notifications.InstallationTag(testPhone) || wire.APS.Alert != capture.sent[0].Alert ||
					bytes.Contains(payload, []byte(primary.ID)) || bytes.Contains(payload, []byte("文章内容")) {
					t.Fatal("invalid APNs edition alert or routing fields")
				}
			}
			messages, err := s.Messages(context.Background(), primary.ID, 20)
			sqltest.Require(t, err)
			if len(messages) != 0 {
				t.Fatal("feed notification inserted chat text")
			}
		})
	}
}

func TestBackgroundFeedNeverOwnsAssistantFocus(t *testing.T) {
	s, ctx := sqltest.Database(t)
	p, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	run, err := s.SubmitFeedRun(ctx, feeddata.RunRequest{ID: "silent-feed", SessionID: p.ID, Model: "fixture", Instruction: "Prepare an edition"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "silent-owner", time.Minute)
	sqltest.Require(t, err)
	if work.ID != run.ID {
		t.Fatal(work.ID)
	}
	if !work.Metadata().BackgroundSilent {
		t.Fatal("missing silent classification")
	}
	status, err := s.AssistantStatus(ctx, p.ID)
	sqltest.Require(t, err)
	if status.WorkID != "" || status.RunningCount != 0 || status.QueuedCount != 0 {
		t.Fatal(status)
	}
	targets, err := s.ActivityTitleTargets(ctx)
	sqltest.Require(t, err)
	for _, target := range targets {
		if target.WorkID == work.ID {
			t.Fatal("feed requested a status title")
		}
	}
}

func TestSystemFeedNotificationPreferenceDoesNotChangeTiming(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sqltest.TaskMovePrimary(t, s)
	sqltest.Require(t, s.ConfigureFeedSystem(ctx, feeddata.SystemConfiguration{Policy: feeddata.ScheduleSystem}))
	before, err := s.FeedSchedule(ctx)
	sqltest.Require(t, err)
	change := before
	change.NotifyEdition, change.NotifyEditionSet = false, true
	saved, err := s.SetFeedSchedule(ctx, change)
	sqltest.Require(t, err)
	if saved.NotifyEdition || saved.Time != before.Time || saved.Policy != before.Policy || saved.Revision <= before.Revision {
		t.Fatal(saved)
	}
	change = saved
	change.Time = "03:17"
	change.NotifyEditionSet = true
	if _, err = s.SetFeedSchedule(ctx, change); err == nil {
		t.Fatal("system timing was writable")
	}
}
