package settings

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/chromium"
	"github.com/dearsprout/sprout/internal/config"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	"github.com/dearsprout/sprout/internal/shared/redact"
)

func typed[T any](valid func(T) bool) func(json.RawMessage) (any, bool) {
	return func(raw json.RawMessage) (any, bool) {
		var value *T
		if json.Unmarshal(raw, &value) != nil || value == nil || !valid(*value) {
			return nil, false
		}
		return *value, true
	}
}
func oneOf(values ...string) func(json.RawMessage) (any, bool) {
	return typed(func(s string) bool { return slices.Contains(values, s) })
}

// Never emit unparsed URLs, JSON, paths, command defaults or account names.
// Free text is limited to the two explicitly editable plain-text settings.
var privateText = regexp.MustCompile(`(?i)://|[@?&={}\[\]"\\]|(?:^|\s)/|(?:token|secret|password|api[_-]?key|authorization|bearer|cookie|private[_-]?key)\b|\bsk-|[a-zA-Z0-9_-]{32,}`)

func publicText(s string) bool {
	return s == "" || modelsettings.PublicRuntimeValue(s) && !privateText.MatchString(s)
}
func publicAgent(s string) bool {
	return chromium.ValidateUserAgent(s) == nil && redact.Log(s) == s && !privateText.MatchString(s)
}
func publicWords(words []string) bool {
	for _, word := range words {
		if !publicText(word) {
			return false
		}
	}
	return true
}

func (v *settingsView) serviceSettings(browser BrowserSettings) {
	cfg := v.current.Routes.Config
	for env, key := range config.SettingNames() {
		path := "settings." + key
		val := cfg.Parameters[env]
		switch key {
		case "feed_system":
			v.feedSettings(path, val)
		case "browser":
			var item *setting
			switch cfg.BrowserPath {
			case "", "disabled", "auto":
				mode := cfg.BrowserPath
				if mode == "" {
					mode = "default"
				}
				item = v.add("settings", path, "", mode)
			default:
				item = v.hidden("settings", path, "", true)
			}
			item.allow("浏览器模式", "auto 或 disabled", "default", oneOf("auto", "disabled"))
			if browser != nil {
				v.add("settings", "settings.browser_available", path, browser.Available()).NeedsRestart = false
			}
		case "browser_user_agent":
			f := v.hidden("settings", path, "", val != "")
			if publicAgent(val) {
				f = v.add("settings", path, "", val)
			}
			f.allow("浏览器用户代理", "不含凭据、地址和控制字符的可打印 ASCII，最多 2048 字节", "", typed(publicAgent))
		case "listen":
			v.add("settings", path, "", cfg.Listen)
		case "network_mode":
			mode := cfg.Network.Mode
			if mode == "" {
				mode = "direct"
			}
			v.add("settings", path, "", mode)
		case "network_dns":
			dns := cfg.Network.DNS
			if dns == "" {
				dns = "system"
			}
			if strings.Contains(dns, "%") {
				v.hidden("settings", path, "", true)
			} else {
				v.add("settings", path, "", dns)
			}
		case "apns_environment":
			val = strings.TrimSpace(val)
			if val == "" {
				val = "production"
			}
			if val == "production" || val == "sandbox" {
				v.add("settings", path, "", val)
			} else {
				v.hidden("settings", path, "", true)
			}
		default:
			v.hidden("settings", path, "", val != "" || key == "workspace_dir" || key == "cache_dir" || key == "database_path")
		}
	}
	v.hidden("settings", "settings.home", "", cfg.Home != "")
	v.hidden("settings", "settings.config", "", cfg.ConfigPath != "")
	for _, key := range []string{"json", "no-start", "timeout"} {
		path := "cli." + key
		value := cfg.CLI[key]
		if key == "timeout" {
			d, err := time.ParseDuration(value)
			if value != "" && err != nil {
				v.hidden("cli", path, "", true)
				continue
			}
			v.add("cli", path, "", d.String()).NeedsRestart = false
		} else {
			b, err := strconv.ParseBool(value)
			if value != "" && err != nil {
				v.hidden("cli", path, "", true)
				continue
			}
			v.add("cli", path, "", b).NeedsRestart = false
		}
	}
	v.hidden("cli", "commands", "", cfg.Sources["commands"] != "").NeedsRestart = false
	n := 0
	for _, path := range slices.Sorted(maps.Keys(cfg.Sources)) {
		if strings.HasPrefix(path, "commands.") && strings.Count(path, ".") >= 2 {
			n++
			v.hidden("cli", fmt.Sprintf("commands.option%d", n), path, true).NeedsRestart = false
		}
	}
	for i, k := range slices.Sorted(maps.Keys(cfg.Secrets)) {
		v.hidden("secrets", fmt.Sprintf("secrets.s%d", i+1), "secrets."+k, cfg.Secrets[k] != "")
	}
	if len(cfg.Secrets) == 0 {
		v.hidden("secrets", "secrets", "", false)
	}
	access := cfg.ExternalAccess
	if access == nil {
		access = &config.ExternalAccess{}
	}
	v.structSettings("external_access", "external_access", "external_access", reflect.ValueOf(*access), nil)
	v.structSettings("security", "security", "security", reflect.ValueOf(cfg.Security), securityDisplay())
	words := cfg.LocalSpeech.Vocabulary
	f := v.hidden("local_speech", "local_speech.vocabulary", "", len(words) > 0)
	if publicWords(words) {
		f = v.add("local_speech", "local_speech.vocabulary", "", words)
	}
	f.allow("听写用户词表", "不重复的普通词语数组，最多 32 条，每条 1–32 字，总计最多 512 字", []string{}, typed(func(words []string) bool {
		return slices.Equal(words, data.Vocabulary(words, 32)) && publicWords(words)
	}))
	v.hidden("local_speech", "local_speech.previous.provider", "", cfg.LocalSpeech.Previous.Provider != "")
	v.hidden("local_speech", "local_speech.previous.model", "", cfg.LocalSpeech.Previous.Model != "")
}

// Recurse only through fixed field names. Newly added leaves, including
// numeric ones, have no display grant until explicitly registered.
func (v *settingsView) structSettings(section, name, path string, obj reflect.Value, display map[string]bool) {
	typ := obj.Type()
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		key, opts, _ := strings.Cut(field.Tag.Get("yaml"), ",")
		if !field.IsExported() || key == "-" {
			continue
		}
		node := obj.Field(i)
		if opts == "inline" {
			v.structSettings(section, name, path, node, display)
			continue
		}
		if key == "" {
			key = strings.ToLower(field.Name)
		}
		full, real := name+"."+key, path+"."+key
		if node.Kind() == reflect.Struct {
			v.structSettings(section, full, real, node, display)
			continue
		}
		if display[real] {
			val := node.Interface()
			if d, ok := val.(time.Duration); ok {
				val = d.String()
			}
			if node.Kind() == reflect.String && key != "protocol" && !publicText(node.String()) {
				v.hidden(section, full, real, !node.IsZero())
				continue
			}
			v.add(section, full, real, val)
		} else {
			v.hidden(section, full, real, !node.IsZero())
		}
	}
}

func securityDisplay() map[string]bool {
	m := map[string]bool{}
	group := func(prefix, keys string) {
		for _, key := range strings.Fields(keys) {
			m["security."+prefix+"."+key] = true
		}
	}
	group("audit", "enabled level retention_days")
	group("approval", "on_model_error on_uncertain sensitive_actions website_defaults.enabled website_defaults.preset")
	for _, prefix := range []string{"approval.voice", "approval.model", "network_egress", "content_safety", "prompt_injection"} {
		group(prefix, "enabled thinking queue_timeout inference_timeout")
		if strings.HasPrefix(prefix, "approval.") {
			group(prefix, "scores.allow_threshold scores.min_margin")
		} else {
			group(prefix, "on_error on_finding")
		}
	}
	group("content_safety.targets", "model_input model_reasoning model_output tool_input")
	group("prompt_injection.sources", "web_content tool_output quoted_content")
	return m
}

func (v *settingsView) feedSettings(path, raw string) {
	var obj map[string]json.RawMessage
	_ = json.Unmarshal([]byte(raw), &obj)
	add := func(k string, val any) *setting {
		f := v.add("feed_system", path+"."+k, path+"."+k, val)
		src := v.current.Routes.Config.Source(path)
		if src == "env" || src == "cli" {
			f.Source = src
		} else {
			keys := obj
			for _, part := range strings.Split(k, ".") {
				var sub json.RawMessage
				for key, value := range keys {
					if strings.EqualFold(key, part) {
						sub = value
					}
				}
				if sub == nil {
					f.Source = "default"
					break
				}
				f.Source = src
				keys = nil
				_ = json.Unmarshal(sub, &keys)
			}
			if f.Source == "default" && k == "anchor" && v.feed.Anchor != "09:00" {
				f.Source = "schedule"
			}
		}
		return f
	}
	add("policy", v.feed.Policy).allow("动态出刊策略", "system 或 activity", feeddata.ScheduleSystem, oneOf(feeddata.ScheduleSystem, feeddata.ScheduleActivity))
	add("anchor", v.feed.Anchor).allow("动态出刊时间", "24 小时制 HH:MM", "09:00", typed(func(s string) bool {
		return s != "" && (feeddata.SystemConfiguration{Anchor: s}).Validate() == nil
	}))
	c := v.feed.Controls
	for k, b := range map[string]bool{"disabled": c.Disabled, "editionsPaused": c.EditionsPaused, "shortsPaused": c.ShortsPaused, "holdout": c.Holdout, "providerBusy": c.ProviderBusy} {
		add("controls."+k, b).Reason = "运营暂停和实验开关请手工修改配置文件。"
	}
}
