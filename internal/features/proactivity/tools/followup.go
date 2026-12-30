package tools

import (
	"context"
	"strings"
	"time"

	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func (r *Tools) RegisterPreferences() {
	r.Add("followup.get", "tools/followup-get", tooldata.Use(tooldata.Parallel, tooldata.Shared, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 followup.get", tooldata.Generic, tooldata.NoActivity)), nil, func(ctx context.Context, _ assistantdata.Invocation, _ rttool.Arguments) (any, error) {
		main, err := r.Preferences.PrimarySession(ctx)
		if err != nil {
			return nil, err
		}
		return r.Preferences.Settings(ctx, main.ID)
	})
	fields := []rttool.Field{{Name: "followups", Kind: "boolean"}, rttool.Optional("guidance"), rttool.Optional("quiet_from"), rttool.Optional("quiet_to"), rttool.Optional("zone")}
	r.Add("followup.set", "tools/followup-set", tooldata.Use(tooldata.Change, tooldata.Root, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 followup.set", tooldata.Generic, tooldata.NoActivity)), fields, func(ctx context.Context, _ assistantdata.Invocation, a rttool.Arguments) (any, error) {
		main, err := r.Preferences.PrimarySession(ctx)
		if err != nil {
			return nil, err
		}
		settings, err := r.Preferences.Settings(ctx, main.ID)
		if err != nil {
			return nil, err
		}
		if len(a) == 0 {
			return nil, rttool.InputError("provide a follow-up preference to change")
		}
		if a.Has("followups") {
			settings.Followups = a.Boolean("followups")
		}
		if a.Has("guidance") {
			settings.Guidance = strings.TrimSpace(a.Text("guidance"))
			if !settings.ValidGuidance() {
				return nil, rttool.InputError("guidance must contain at most 1000 characters and no nulls")
			}
		}
		if a.Has("zone") {
			settings.TimeZone = a.Text("zone")
		}
		if a.Has("quiet_from") {
			settings.QuietFrom = a.Text("quiet_from")
		}
		if a.Has("quiet_to") {
			settings.QuietTo = a.Text("quiet_to")
		}
		if settings.QuietFrom != "" || settings.QuietTo != "" {
			for _, hm := range []string{settings.QuietFrom, settings.QuietTo} {
				if _, err := time.Parse("15:04", hm); err != nil || len(hm) != 5 {
					return nil, rttool.InputError("provide quiet_from and quiet_to as HH:MM")
				}
			}
			if settings.QuietFrom == settings.QuietTo {
				return nil, rttool.InputError("quiet period start and end must differ")
			}
			if settings.TimeZone == "" {
				return nil, rttool.InputError("provide a time zone for quiet hours")
			}
		}
		if settings.TimeZone != "" {
			if _, err := time.LoadLocation(settings.TimeZone); err != nil {
				return nil, rttool.InputError("invalid time zone")
			}
		}
		err = r.Preferences.SetSettings(ctx, main.ID, settings)
		return settings, err
	})
}
