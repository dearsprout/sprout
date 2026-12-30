package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/service"
	"github.com/dearsprout/sprout/internal/bootstrap/update"
	"github.com/dearsprout/sprout/internal/config"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	setuptools "github.com/dearsprout/sprout/internal/features/setup/tools"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type BrowserSettings interface {
	ApplySettings(string, string)
	Available() bool
}
type Instance struct {
	LiveModels
	service.Restarter
	Browser BrowserSettings
	*update.Service
}

type setting struct {
	setuptools.Setting
	section, path string
	parse         func(json.RawMessage) (any, bool)
	reset         any
}
type settingsView struct {
	current                *assembled
	fields                 map[string]*setting
	revision, feedRevision int64
	feed                   feeddata.SystemConfiguration
}

const changedSettings = tool.InputError("配置已变化，请重新读取。")
const fileOnly = "此项涉及服务或私有配置，请手工修改配置文件。"
const settingsOnly = "密钥、账号和模型连接请在设置页处理，服务地址和协议请手工修改配置文件。"
const overridden = "启动参数或环境变量覆盖了此项，请先在启动环境中移除覆盖并重启。"

func readOnlyReason(field string) string {
	group, _, _ := strings.Cut(field, ".")
	switch group {
	case "security", "level", "permissions":
		return "安全和审批设置不能代改，请在设置页处理，服务安全策略请手工修改配置文件。"
	case "secrets":
		return "外部服务密钥请手工写入配置文件，不能在聊天中填写。"
	case "model_providers", "roles", "runtimes", "local_speech":
		return settingsOnly
	case "settings":
		if strings.HasSuffix(field, "_token") || strings.Contains(field, "key") {
			return "服务凭据不在设置页代改范围内，请手工修改配置文件。"
		}
	case "search":
		return "只能调整已有内置来源的启用状态和权重，其他来源或地址请手工修改搜索配置文件。"
	}
	return fileOnly
}

func (v *settingsView) add(section, field, path string, value any) *setting {
	if path == "" {
		path = field
	}
	item := &setting{section: section, path: path, Setting: setuptools.Setting{Value: value, Source: v.current.Routes.Config.Source(path), NeedsRestart: true}}
	v.fields[field] = item
	return item
}
func (v *settingsView) hidden(section, field, path string, present bool) *setting {
	item := v.add(section, field, path, nil)
	item.Configured = &present
	return item
}
func (f *setting) allow(label, allowed string, reset any, parse func(json.RawMessage) (any, bool)) {
	f.NeedsRestart = false
	f.Label = label
	if f.Source == "env" || f.Source == "cli" {
		f.Reason = overridden
	}
	if f.Reason != "" {
		return
	}
	f.Editable = true
	f.Allowed = allowed
	f.parse = parse
	f.reset = reset
}

func (s Instance) view(ctx context.Context) (*settingsView, error) {
	current := s.Catalogs.Load()
	cfg := current.Routes.Config
	v := &settingsView{current: current, fields: map[string]*setting{}, feed: cfg.FeedSystem}
	if s.Restarter.Store != nil {
		var err error
		v.feed, v.feedRevision, err = s.Restarter.Store.FeedSystemState(ctx)
		if err != nil {
			return nil, tool.InputError("无法读取动态出刊设置，请稍后再试。")
		}
	}
	if v.feed.Anchor == "" {
		v.feed.Anchor = "09:00"
	}
	if v.feed.Controls == nil {
		v.feed.Controls = &feeddata.SystemControls{}
	}
	// An approval binds both files and the actual schedule, including changes
	// made outside chat. Never return a provider name or use one as a field ID.
	if cfg.ConfigRevision != 0 {
		v.revision = config.FileRevision(fmt.Appendf(nil, "%d/%s/%d", cfg.ConfigRevision, current.catalog.Version(), v.feedRevision))
	}
	v.serviceSettings(s.Browser)
	v.modelSettings()
	v.searchSettings()
	for _, f := range v.fields {
		if v.revision == 0 && f.Editable {
			f.Editable = false
			f.Reason = "缺少可写配置文件，请先在设置页完成配置。"
			f.Allowed = ""
		}
	}
	return v, nil
}

func (s Instance) Settings(ctx context.Context, section string) (setuptools.Settings, error) {
	v, err := s.view(ctx)
	if err != nil {
		return setuptools.Settings{}, err
	}
	out := setuptools.Settings{Revision: v.revision}
	if section == "" {
		out.Sections = map[string]setuptools.Section{}
		for _, name := range slices.Sorted(maps.Keys(v.fields)) {
			f := v.fields[name]
			group := out.Sections[f.section]
			group.Count++
			if f.Editable {
				group.Editable = append(group.Editable, name)
			}
			out.Sections[f.section] = group
		}
		return out, nil
	}
	out.Items = map[string]setuptools.Setting{}
	for name, f := range v.fields {
		if f.section == section {
			out.Items[name] = f.Setting
		}
	}
	if len(out.Items) == 0 {
		return setuptools.Settings{}, tool.InputError("未找到该设置分组，请先不带 section 查看总览。")
	}
	return out, nil
}

type settingChange struct {
	view           *settingsView
	item           *setting
	field          string
	value, display any
}

func (s Instance) change(ctx context.Context, rev int64, field string, raw json.RawMessage) (settingChange, error) {
	v, err := s.view(ctx)
	if err != nil {
		return settingChange{}, err
	}
	f := v.fields[field]
	if f == nil {
		return settingChange{}, tool.InputError(readOnlyReason(field))
	}
	if !f.Editable {
		if f.Reason != "" {
			return settingChange{}, tool.InputError(f.Reason)
		}
		return settingChange{}, tool.InputError(readOnlyReason(field))
	}
	if rev != v.revision || rev == 0 {
		return settingChange{}, changedSettings
	}
	c := settingChange{view: v, item: f, field: field, display: f.reset}
	if string(raw) != "null" {
		value, ok := f.parse(raw)
		if !ok {
			return settingChange{}, tool.InputError("取值无效，请使用" + f.Allowed + "，或用 null 恢复默认。")
		}
		c.value, c.display = value, value
	}
	return c, nil
}

func settingText(v any) string {
	if v == nil {
		return "已配置（内容已隐藏）"
	}
	if s, ok := v.(string); ok {
		switch s {
		case "default":
			return "默认值"
		case "disabled":
			return "停用"
		case "enabled":
			return "启用"
		case "auto":
			return "自动检测"
		case "":
			return "未设置"
		}
	}
	b, _ := json.Marshal(v)
	return string(b)
}
func (s Instance) PreviewSetting(ctx context.Context, revision int64, field string, raw json.RawMessage) (string, string, error) {
	c, err := s.change(ctx, revision, field, raw)
	if err != nil {
		return "", "", err
	}
	after := settingText(c.display)
	if c.value == nil {
		after = "恢复默认（" + after + "）"
	}
	scope := "新任务"
	switch c.item.section {
	case "call":
		scope = "新通话"
	case "settings":
		scope = "新启动的浏览器"
	case "local_speech":
		scope = "新听写"
	case "search":
		scope = "新查询"
	case "feed_system":
		scope = "下次调度"
	}
	return "修改" + c.item.Label, fmt.Sprintf("%s 从 %s 改为 %s，%s生效。", c.item.Label, settingText(c.item.Value), after, scope), nil
}

func (s Instance) SetSetting(ctx context.Context, revision int64, field string, raw json.RawMessage) (setuptools.SettingResult, error) {
	var result setuptools.SettingResult
	c, err := s.change(ctx, revision, field, raw)
	if err != nil {
		return result, err
	}
	if c.item.section == "search" {
		err = s.saveSearch(ctx, c)
	} else {
		result.NeedsRestart, err = s.saveSetting(ctx, c)
	}
	if errors.Is(err, record.ErrConflict) {
		return result, changedSettings
	}
	if err != nil {
		return result, tool.InputError("配置未保存，请检查字段取值、模型支持和配置文件后重试。")
	}
	result.Field = field
	result.Value = c.display
	if v, e := s.view(ctx); e == nil {
		result.Revision = v.revision
		if f := v.fields[field]; f != nil && !result.NeedsRestart {
			result.Value = f.Value
		}
	}
	return result, nil
}

func (s Instance) saveSetting(ctx context.Context, c settingChange) (bool, error) {
	path := strings.Split(c.item.path, ".")
	feed := c.item.section == "feed_system"
	restart := false
	_, err := s.publishConfig(ctx, c.view.current.Routes.Config.ConfigRevision, func(raw []byte, cfg Options) ([]byte, error) {
		if s.Catalogs.Load() != c.view.current {
			return nil, record.ErrConflict
		}
		if feed {
			return config.EditFeedSystem(raw, cfg.Parameters["SPROUT_FEED_SYSTEM"], path[2], c.value)
		}
		return config.EditSetting(raw, path, c.value)
	}, func(cfg Options, next *ModelRoutes, _ *llm.Client) error {
		after := next.Config
		if !reflect.DeepEqual(cfg.Security, after.Security) || !maps.Equal(cfg.Secrets, after.Secrets) || !maps.Equal(cfg.ProviderOverrides, after.ProviderOverrides) || cfg.ModelOverride != after.ModelOverride {
			return record.ErrConflict
		}
		// EditSetting verifies the entire YAML delta. Refuse a newly introduced
		// environment override even when it coincidentally has the proposed value.
		sourcePath := c.item.path
		if feed {
			sourcePath = "settings.feed_system"
		}
		if src := after.Source(sourcePath); src == "env" || src == "cli" {
			return record.ErrConflict
		}
		if len(path) == 3 && path[0] == "roles" && path[2] == "thinking" && after.ResolveRole(path[1]).External() {
			return next.inspectRoles(ctx, c.view.current.Routes, []data.Role{data.Role(path[1])}, nil)
		}
		return nil
	}, func(cfg Options, rename func() error) error {
		if feed && s.Restarter.Store != nil {
			active := c.view.feed
			active.Controls = nil
			if path[2] == "anchor" {
				active.Anchor = c.display.(string)
			} else {
				active.Policy = c.display.(string)
			}
			renamed := false
			err := s.Restarter.Store.PublishFeedSystem(ctx, active, c.view.feedRevision, func() error {
				if err := rename(); err != nil {
					return err
				}
				renamed = true
				return nil
			})
			if !renamed {
				return err
			}
			// A commit error following rename leaves the validated file authoritative.
			restart = err != nil
			return nil
		}
		if err := rename(); err != nil {
			return err
		}
		if s.Browser != nil && (c.field == "settings.browser" || c.field == "settings.browser_user_agent") {
			s.Browser.ApplySettings(cfg.BrowserPath, cfg.BrowserUserAgent)
		}
		return nil
	})
	return restart, err
}

func (s LiveModels) Updates(cfg Options, store *sqlite.Store) *update.Service {
	opts := cfg.UpdateOptions()
	return &update.Service{Config: opts, Store: store, Launch: opts.LaunchUpdate,
		ReadMode: func() string { return s.Catalogs.Load().Routes.Config.Updates.Mode },
		SaveMode: func(ctx context.Context, mode string) error {
			return s.saveServiceSetting(ctx, []string{"updates", "mode"}, mode, nil)
		},
	}
}
