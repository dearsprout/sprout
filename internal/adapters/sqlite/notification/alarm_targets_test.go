package notification_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	tools "github.com/dearsprout/sprout/internal/bootstrap/tools"
	alarm "github.com/dearsprout/sprout/internal/features/alarms/contract"
	"github.com/dearsprout/sprout/internal/features/notifications"
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
	sched "github.com/dearsprout/sprout/internal/features/schedules/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

type alarmSender func(context.Context, notificationsdata.Request) notificationsdata.Outcome

func (f alarmSender) Send(ctx context.Context, req notificationsdata.Request) notificationsdata.Outcome {
	return f(ctx, req)
}

func TestAlarmDeviceSelectionAndWake(t *testing.T) {
	for _, scheduled := range []bool{false, true} {
		t.Run(fmt.Sprintf("scheduled=%v", scheduled), func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			if scheduled {
				_, err = s.CreateTask(ctx, sched.Task{SessionID: session.ID, Mode: sched.TaskFollowup, Text: "设置一个十分钟倒计时", Due: time.Now()})
				sqltest.Require(t, err)
				sqltest.Require(t, s.Tick(ctx, time.Now()))
			} else {
				_, err = s.Submit(ctx, work.Submission{SessionID: session.ID, Text: "设置一个十分钟倒计时"})
				sqltest.Require(t, err)
			}
			w, err := s.Claim(ctx, "alarm", time.Minute)
			sqltest.Require(t, err)
			if !w.UserDeviceWork() || w.UserScheduledTask != scheduled {
				t.Fatalf("device role %s/%s %v", w.Kind, w.SessionKind, w.UserScheduledTask)
			}
			if _, err = s.AlarmTarget(ctx, w); !errors.Is(err, alarm.ErrNoPhone) {
				t.Fatal(err)
			}
			const old = "a0b1c2d3-e4f5-4678-9012-abcdef123456"
			const recent = "a0b1c2d3-e4f5-4678-9012-abcdef123457"
			registry := tools.New(s, nil, nil, nil, nil, nil)
			checkUnavailable := func(message string) {
				t.Helper()
				for name, args := range map[string]string{
					"alarm.create": `{"kind":"timer","seconds":600,"title":"倒计时"}`,
					"alarm.list":   `{}`,
					"alarm.cancel": `{"title":"倒计时"}`,
				} {
					call := tool.Call{ToolCall: llm.ToolCall{Name: name, ID: name, Arguments: args}, Step: 1}
					if result := sqltest.Invoke(registry, ctx, w, call); !strings.Contains(result, message) {
						t.Fatalf("%s: %s", name, result)
					}
				}
			}
			checkUnavailable("当前没有连接 iPhone，无法设置系统闹钟。可以改用 cron.create 创建定时提醒。")
			_, err = s.RegisterIOSInstallation(ctx, old, [32]byte{}, alarm.DeniedAuthorization)
			sqltest.Require(t, err)
			checkUnavailable("没有已授权闹钟的 iPhone。请在 iPhone 上打开 Sprout 并允许使用闹钟。")
			for i, id := range []string{old, recent, "a0b1c2d3-e4f5-4678-9012-abcdef123458"} {
				auth := alarm.Authorized
				if i == 2 {
					auth = alarm.DeniedAuthorization
				}
				_, err = s.RegisterIOSInstallation(ctx, id, [32]byte{byte(i)}, auth)
				sqltest.Require(t, err)
			}
			target, err := s.AlarmTarget(ctx, w)
			sqltest.Require(t, err)
			if target.ID != recent {
				t.Fatal(target)
			}
			enabled, auth := false, notificationsdata.Denied
			token := []byte{1, 2, 3, 4}
			settings, err := s.SetIOSNotificationSettings(ctx, recent, notificationsdata.SettingsChange{Enabled: &enabled, Authorization: &auth, TokenPresent: true, Token: token})
			sqltest.Require(t, err)
			if settings.Enabled || !settings.TokenRegistered {
				t.Fatal(settings)
			}
			sends := 0
			push := alarmSender(func(ctx context.Context, req notificationsdata.Request) notificationsdata.Outcome {
				sends++
				if req.Push != notificationsdata.AlarmPush || !bytes.Equal(req.Token, token) || req.InstallationTag != notifications.InstallationTag(recent) {
					t.Error("incorrect wake")
				}
				// Must observe the committed command in a separate DB operation.
				commands, err := s.IOSAlarmCommands(ctx, recent)
				if err != nil || len(commands) != 1 || commands[0].ID != req.ID {
					t.Error("push before commit", err)
				}
				return notificationsdata.Outcome{Kind: notificationsdata.Accepted}
			})
			r := tools.New(s, nil, nil, nil, nil, nil, tools.WithDeviceActions(nil, push))
			call := tool.Call{ToolCall: llm.ToolCall{Name: "alarm.create", ID: "countdown", Arguments: `{"kind":"timer","seconds":600,"title":"倒计时"}`}, Step: 1}
			got := sqltest.Invoke(r, ctx, w, call)
			if !strings.Contains(got, "尚未确认") || !strings.Contains(got, "iPhone · "+notifications.InstallationTag(recent)[:6]) || strings.Contains(got, recent) || sends != 1 {
				t.Fatal(got, sends)
			}
			sqltest.Require(t, s.IOSNotificationPresence(ctx, old, true))
			target, err = s.AlarmTarget(ctx, w)
			sqltest.Require(t, err)
			if target.ID != old {
				t.Fatal(target)
			}
			if again := sqltest.Invoke(r, ctx, w, call); again != got || sends != 1 {
				t.Fatal("replay changed device or sent again", again)
			}
			sqltest.Require(t, s.IOSNotificationPresence(ctx, recent, true))
			if token, err := s.AlarmWakeTarget(ctx, recent); err != nil || token != nil {
				t.Fatal("foreground wake")
			}
			_, err = s.Pool.ExecContext(ctx, `UPDATE alarm_commands SET expires_at=strftime('%Y-%m-%d %H:%M:%f','now','+20 seconds')||'000000+00:00'`)
			sqltest.Require(t, err)
			commands, err := s.IOSAlarmCommands(ctx, recent)
			sqltest.Require(t, err)
			if len(commands) != 1 || commands[0].Schedule.Seconds > 21 || commands[0].Schedule.Seconds < 18 {
				t.Fatal(commands)
			}
			fire := time.Now().Add(8 * time.Hour).UTC().Truncate(time.Second)
			call.ID = "once"
			call.Arguments = fmt.Sprintf(`{"kind":"once","title":"出门","fire_at":%q}`, fire.Format(time.RFC3339))
			got = sqltest.Invoke(tools.New(s, nil, nil, nil, nil, nil), ctx, w, call)
			if !strings.Contains(got, "尚未确认") || sends != 1 {
				t.Fatal(got)
			}
			commands, err = s.IOSAlarmCommands(ctx, recent)
			sqltest.Require(t, err)
			if len(commands) != 2 || !commands[1].ExpiresAt.Equal(fire) {
				t.Fatal(commands)
			}
			_, err = s.Pool.ExecContext(ctx, `UPDATE alarm_commands SET expires_at=utc_now()`)
			sqltest.Require(t, err)
			commands, err = s.IOSAlarmCommands(ctx, recent)
			sqltest.Require(t, err)
			if len(commands) != 0 {
				t.Fatal("expired one-time commands returned", commands)
			}
			items, err := s.IOSAlarms(ctx, recent)
			sqltest.Require(t, err)
			if len(items) != 2 || items[0].State != alarm.Expired || items[1].State != alarm.Expired {
				t.Fatal(items)
			}
		})
	}
}
