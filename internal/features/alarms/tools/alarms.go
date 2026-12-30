package tools

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	alarmsdata "github.com/dearsprout/sprout/internal/features/alarms/contract"
	"github.com/dearsprout/sprout/internal/features/notifications"
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type Tools struct {
	*assistantdata.Registration
	Store any
	Push  notifications.Provider
}

type iosAlarmStore interface {
	AlarmTarget(context.Context, workdata.Work) (alarmsdata.Installation, error)
	AlarmWakeTarget(context.Context, string) ([]byte, error)
	CreateIOSAlarm(context.Context, workdata.Work, string, string, alarmsdata.Schedule) (alarmsdata.Alarm, error)
	CancelIOSAlarm(context.Context, workdata.Work, string, string, string) (alarmsdata.Alarm, error)
	IOSAlarms(context.Context, string) ([]alarmsdata.Alarm, error)
}

func (r *Tools) RegisterIOSAlarms() {
	store, ok := r.Store.(iosAlarmStore)
	if !ok {
		return
	}
	r.Add("alarm.create", "tools/alarm-create", tooldata.Use(tooldata.Change, tooldata.UserDevice, tooldata.Always, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 alarm.create", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{
		rttool.Required("kind"), rttool.Required("title"), {Name: "seconds", Kind: "integer"}, rttool.Optional("fire_at"),
		{Name: "hour", Kind: "integer"}, {Name: "minute", Kind: "integer"}, {Name: "weekdays", Kind: "integer_array"},
	}, func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
		schedule := alarmsdata.Schedule{Kind: a.Text("kind"), Seconds: a.Integer("seconds")}
		if a.Has("fire_at") {
			date, err := time.Parse(time.RFC3339Nano, a.Text("fire_at"))
			if err != nil {
				return nil, rttool.InputError("fire_at must be an absolute RFC3339 date and time with an offset")
			}
			schedule.FireAt = date.UTC()
		}
		if a.Has("hour") {
			value := a.Integer("hour")
			if value < 0 || value > 23 {
				return nil, rttool.InputError("hour must be between 0 and 23")
			}
			hour := int(value)
			schedule.Hour = &hour
		}
		if a.Has("minute") {
			value := a.Integer("minute")
			if value < 0 || value > 59 {
				return nil, rttool.InputError("minute must be between 0 and 59")
			}
			minute := int(value)
			schedule.Minute = &minute
		}
		if a.Has("weekdays") {
			_ = json.Unmarshal(a["weekdays"], &schedule.Weekdays)
		}
		result, err := store.CreateIOSAlarm(ctx, work.Work, work.EffectID(), a.Text("title"), schedule)
		return r.alarmToolResult(ctx, store, result, err)
	})
	r.Add("alarm.list", "tools/alarm-list", tooldata.Use(tooldata.Serial, tooldata.UserDevice, tooldata.Always, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 alarm.list", tooldata.Generic, tooldata.NoActivity)), nil, func(ctx context.Context, work assistantdata.Invocation, _ rttool.Arguments) (any, error) {
		target, err := store.AlarmTarget(ctx, work.Work)
		if err != nil {
			return r.alarmToolResult(ctx, store, alarmsdata.Alarm{}, err)
		}
		found, err := store.IOSAlarms(ctx, target.ID)
		if found == nil {
			found = []alarmsdata.Alarm{}
		}
		return map[string]any{"device": deviceLabel(target.ID), "alarms": found}, err
	})
	r.Add("alarm.cancel", "tools/alarm-cancel", tooldata.Use(tooldata.Change, tooldata.UserDevice, tooldata.Always, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 alarm.cancel", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Optional("alarm_id"), rttool.Optional("title")},
		func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
			result, err := store.CancelIOSAlarm(ctx, work.Work, work.EffectID(), a.Text("alarm_id"), a.Text("title"))
			return r.alarmToolResult(ctx, store, result, err)
		})
}

func deviceLabel(id string) string {
	return "iPhone · " + notifications.InstallationTag(id)[:6]
}

func (r *Tools) alarmToolResult(ctx context.Context, store iosAlarmStore, result alarmsdata.Alarm, err error) (any, error) {
	switch {
	case errors.Is(err, alarmsdata.ErrNoPhone), errors.Is(err, alarmsdata.ErrNoAuthorizedPhone), errors.Is(err, alarmsdata.ErrAmbiguous):
		return nil, rttool.InputError(err.Error())
	case errors.Is(err, recorderr.ErrNotFound):
		return nil, rttool.InputError("alarm not found on this iPhone")
	case err != nil:
		return nil, err
	}
	confirmation := "手机尚未确认。请打开这台 iPhone 上的 Sprout 同步，确认前不能说已设好或已取消。"
	if r.Push != nil && result.NewCommand && result.State == alarmsdata.Submitted {
		if token, err := store.AlarmWakeTarget(ctx, result.InstallationID); err == nil && len(token) > 0 {
			wake, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			r.Push.Send(wake, notificationsdata.Request{Push: notificationsdata.AlarmPush, ID: result.CommandID, Token: token, InstallationTag: notifications.InstallationTag(result.InstallationID)})
		}
	}
	switch result.State {
	case alarmsdata.Scheduled:
		confirmation = "The iPhone confirmed scheduling. Ringing has not been confirmed."
	case alarmsdata.Cancelled:
		confirmation = "The iPhone confirmed the alarm is no longer scheduled."
	case alarmsdata.Denied:
		confirmation = "The iPhone denied AlarmKit permission. The requested action was not completed."
	case alarmsdata.Unsupported:
		confirmation = "AlarmKit is unavailable on this device."
	case alarmsdata.Failed:
		confirmation = "The iPhone reported a failure. The requested action was not confirmed."
	case alarmsdata.Expired:
		confirmation = "The command expired without system confirmation."
	}
	if result.Action == alarmsdata.Cancel && result.NeedsVerification && result.LastConfirmed != nil &&
		result.LastConfirmed.State == alarmsdata.Scheduled {
		confirmation += " The previous schedule was device-confirmed; the iPhone has not confirmed its cancellation."
	}
	return struct {
		alarmsdata.Alarm
		Device       string `json:"device"`
		Confirmation string `json:"confirmation"`
	}{result, deviceLabel(result.InstallationID), confirmation}, nil
}
