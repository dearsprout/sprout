package settings

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/realtime"
	"github.com/dearsprout/sprout/internal/config"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

var settingRoleLabels = map[string]string{"main": "主聊", "background": "后台", "summary": "摘要", "browser": "浏览", "feed": "动态编发", "organize": "目标整理"}

func effort(value llm.ThinkingMode) string {
	if value == "" {
		return "default"
	}
	return string(value)
}

func (v *settingsView) modelSettings() {
	routes := v.current.Routes
	cfg := routes.Config
	providers := map[string]string{"": "", data.LocalProvider: data.LocalProvider}
	runtimes := map[string]string{"": "builtin", "builtin": "builtin"}
	for i, id := range cfg.providerIDs() {
		alias := fmt.Sprintf("p%d", i+1)
		providers[id] = alias
		p := cfg.ModelProviders[id]
		path, name := "model_providers."+id, "model_providers."+alias
		show := map[string]bool{}
		for _, key := range []string{"protocol", "cache_control", "concurrency", "queue_capacity"} {
			show[path+"."+key] = true
		}
		v.structSettings("model_providers", name, path, reflect.ValueOf(p), show)
		for key, val := range map[string]string{"voice": p.Voice, "input_transcription_model": p.InputTranscriptionModel, "model": p.Model} {
			if publicText(val) && !strings.Contains(val, "/") {
				v.add("model_providers", name+"."+key, path+"."+key, val)
			}
		}
		if publicWords(p.SupportedVoices) && len(p.SupportedVoices) > 0 {
			v.add("model_providers", name+".supported_voices", path+".supported_voices", p.SupportedVoices)
		}
		for index, spec := range p.Models {
			prefix := fmt.Sprintf("%s.models.%d", name, index+1)
			for key, val := range map[string]any{"context_window": spec.ContextWindow, "max_output_tokens": spec.MaxOutputTokens, "force_tool": spec.ForceTool} {
				v.add("model_providers", prefix+"."+key, path+".models", val)
			}
			if publicText(spec.Name) && !strings.Contains(spec.Name, "/") {
				v.add("model_providers", prefix+".name", path+".models", spec.Name)
			} else {
				v.hidden("model_providers", prefix+".name", path+".models", true)
			}
			if slices.ContainsFunc(spec.Inputs, func(m llm.Modality) bool { return m != "text" && m != "image" }) {
				v.hidden("model_providers", prefix+".inputs", path+".models", true)
			} else {
				v.add("model_providers", prefix+".inputs", path+".models", append([]llm.Modality{}, spec.Inputs...))
			}
			if slices.ContainsFunc(spec.Thinking, func(m llm.ThinkingMode) bool { return !m.Valid() }) {
				v.hidden("model_providers", prefix+".thinking", path+".models", true)
			} else {
				v.add("model_providers", prefix+".thinking", path+".models", append([]llm.ThinkingMode{}, spec.Thinking...))
			}
		}
		if audioProtocol(p, true) != "" {
			v.callSettings(name, path, id, p)
		}
	}
	if len(cfg.ModelProviders) == 0 {
		v.hidden("model_providers", "model_providers", "", false)
	}
	for i, id := range slices.Sorted(maps.Keys(cfg.Runtimes)) {
		alias := fmt.Sprintf("r%d", i+1)
		runtimes[id] = alias
		path := "runtimes." + id
		v.structSettings("runtimes", "runtimes."+alias, path, reflect.ValueOf(cfg.Runtimes[id]), map[string]bool{path + ".type": true})
	}
	if len(cfg.Runtimes) == 0 {
		v.hidden("runtimes", "runtimes", "", false)
	}
	selection := func(section, prefix, id, model string) {
		v.add(section, prefix+".provider", "", providers[id]).NeedsRestart = false
		if publicText(model) && !strings.Contains(model, "/") {
			v.add(section, prefix+".model", "", model).NeedsRestart = false
		} else {
			v.hidden(section, prefix+".model", "", model != "").NeedsRestart = false
		}
	}
	for name, sel := range map[string]config.ModelSelection{"image": cfg.Models.Image, "video": cfg.Models.Video, "speech": cfg.Models.Speech, "call": cfg.Models.Call, "synthesis": cfg.Models.Synthesis} {
		if !cfg.ResolveRole(name).External() || cfg.BuiltinPath(name) != "roles."+name {
			selection("roles", cfg.BuiltinPath(name), sel.Provider, sel.Model)
		}
	}
	for name, explicit := range cfg.Models.TextRoles() {
		sel := cfg.Models.TextRole(name)
		prefix := cfg.BuiltinPath(name)
		nested := prefix != "roles."+name
		if !nested && cfg.ResolveRole(name).External() {
			continue
		}
		v.add("roles", prefix+".image_input", "", sel.ImageInput).NeedsRestart = false
		timeout := sel.Timeout
		if timeout == "" {
			timeout = "default"
		}
		limit := v.add("roles", prefix+".timeout", "", timeout)
		if explicit.Provider == "" || explicit.Model == "" {
			base := "main"
			if name == "browser" && cfg.Models.Background.Provider != "" {
				base = "background"
			}
			for _, key := range []string{"image_input", "timeout"} {
				v.fields[prefix+"."+key].Source = cfg.Source(cfg.BuiltinPath(base) + "." + key)
			}
			limit.Reason = "该岗位未单独配置，请先在设置页选择岗位模型。"
		}
		label := settingRoleLabels[name]
		if nested {
			selection("roles", prefix, sel.Provider, sel.Model)
			thinking := v.add("roles", prefix+".thinking", "", effort(sel.Thinking))
			thinking.Reason = limit.Reason
			v.allowBuiltin(thinking, label+"基础思考模式", sel, "default")
		}
		limit.allow(label+"岗位时限", "1s 到 10m 的时长字符串", "default", typed(func(s string) bool {
			d, e := time.ParseDuration(s)
			return len(s) <= 20 && e == nil && d >= time.Second && d <= 10*time.Minute
		}))
	}
	v.add("roles", "roles.image.runtime", "", runtimes[cfg.Roles["image"].Runtime]).NeedsRestart = false
	for _, name := range config.TextRoleNames() {
		r := cfg.ResolveRole(name)
		prefix := "roles." + name
		label := settingRoleLabels[name] + "岗位思考强度"
		v.add("roles", prefix+".runtime", "", runtimes[r.Runtime]).NeedsRestart = false
		reset := cfg.Config
		reset.Roles = maps.Clone(cfg.Roles)
		if reset.Roles == nil {
			reset.Roles = map[string]config.Role{}
		}
		plain := cfg.Roles[name]
		plain.Thinking = ""
		reset.Roles[name] = plain
		if r.External() {
			selection("roles", prefix, "", r.Model)
			delete(v.fields, prefix+".provider")
			for _, key := range []string{"runtime", "model"} {
				v.fields[prefix+"."+key].Source = roleSource(cfg.Config, name, key)
			}
			levels := []string{"default", "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
			value := effort(r.Thinking)
			f := v.hidden("roles", prefix+".thinking", "", r.Thinking != "")
			if slices.Contains(levels, value) {
				f = v.add("roles", prefix+".thinking", "", value)
			}
			fallback := effort(reset.ResolveRole(name).Thinking)
			if !slices.Contains(levels, fallback) {
				fallback = "继承上级"
			}
			f.Source = roleSource(cfg.Config, name, "thinking")
			f.allow(label, strings.Join(levels, "、")+" 中当前运行时目录支持的档位", fallback, oneOf(levels...))
		} else {
			sel := effectiveBuiltin(cfg, name)
			selection("roles", prefix, sel.Provider, sel.Model)
			f := v.add("roles", prefix+".thinking", "", effort(sel.Thinking))
			base := name
			if base == "organize" || base == "feed" {
				base = "background"
			}
			if cfg.Models.TextRoles()[base].Provider == "" {
				if base == "browser" && cfg.Models.Background.Provider != "" {
					base = "background"
				} else {
					base = "main"
				}
			}
			for _, key := range []string{"model", "provider", "thinking"} {
				item := v.fields[prefix+"."+key]
				if item.Source == "default" {
					item.Source = cfg.Source(cfg.BuiltinPath(base) + "." + key)
				}
			}
			fallback := effort(reset.BuiltinRole(name).Thinking)
			if cfg.BuiltinPath(name) == prefix && cfg.Models.TextRoles()[name].Provider != "" {
				fallback = "default"
			}
			v.allowBuiltin(f, label, sel, fallback)
		}
	}
}
func roleSource(cfg config.Config, name, key string) string {
	for name != "" {
		if src := cfg.Source("roles." + name + "." + key); src != "default" {
			return src
		}
		parent := config.ParentRole(name)
		if parent == "" || cfg.ResolveRole(parent).Runtime != cfg.ResolveRole(name).Runtime {
			break
		}
		name = parent
	}
	return "default"
}

func (v *settingsView) allowBuiltin(f *setting, label string, sel config.TextSelection, reset string) {
	m := v.current.Routes
	levels := []string{"default"}
	if sel.Provider != "" && sel.Model != "" {
		for _, level := range m.Settings.BuiltinModel(sel.Provider, sel.Model).Thinking {
			if level == "enabled" || level == "disabled" || level == "low" {
				levels = append(levels, level)
			}
		}
	}
	if len(levels) == 1 && f.Reason == "" {
		f.Reason = "当前模型未提供思考档位，请在设置页选择支持的模型。"
	}
	f.allow(label, strings.Join(levels, "、"), reset, oneOf(levels...))
}

func (v *settingsView) callSettings(name, path, id string, p config.ModelProvider) {
	cfg := v.current.Routes.Config
	label := "通话连接 " + strings.TrimPrefix(name, "model_providers.") + " "
	if cfg.Models.Call.Provider == id {
		label = "当前" + label
	}
	add := func(key string, value any) *setting {
		full := name + "." + key
		item := v.add("call", full, path+"."+key, value)
		if cfg.ProviderOverrides[id] {
			item.Source = cfg.Source(path)
			item.Reason = overridden
		}
		return item
	}
	ms := func(key, desc string, ptr *int, fallback, low, high int) {
		value := fallback
		if ptr != nil {
			value = *ptr
		}
		add(key, value).allow(label+desc, fmt.Sprintf("%d–%d 毫秒的整数", low, high), fallback, typed(func(n int) bool { return n >= low && n <= high }))
	}
	ms("transcript_wait_ms", "转写等待时间", p.TranscriptWaitMS, realtime.DefaultTranscriptWaitMS, 1, 30000)
	ms("barge_in_ms", "插话判定时间", p.BargeInMS, realtime.DefaultBargeInMS, 100, 2000)
	protocol := audioProtocol(p, true)
	models := audioModels(p, cfg.Models.Call, id)
	var turn realtime.TurnDetectionConfig
	if p.TurnDetection != nil {
		turn = realtime.TurnDetectionConfig(*p.TurnDetection)
	}
	current, _ := turn.Effective(protocol, "")
	fallback, _ := (realtime.TurnDetectionConfig{}).Effective(protocol, "")
	limits := "对象，type 为 server_vad，silence_duration_ms 200–6000"
	switch protocol {
	case realtime.TokenPlanAudio:
		limits += "，threshold -1–1。也可用 smart_turn 或 smart_turn_v2，仅可带 threshold"
	case realtime.DashScopeOmni:
		limits += "，threshold -1–1，prefix_padding_ms 0–2000。支持时可用 semantic_vad"
	default:
		limits += "，threshold 0–1，prefix_padding_ms 0–2000。semantic_vad 仅可带 eagerness（low、medium、high、auto）"
	}
	add("turn_detection", current).allow(label+"轮次检测", limits, fallback, func(raw json.RawMessage) (any, bool) {
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil || obj["type"] == nil {
			return nil, false
		}
		for k, x := range obj {
			if !slices.Contains([]string{"type", "threshold", "silence_duration_ms", "prefix_padding_ms", "eagerness"}, k) || string(x) == "null" {
				return nil, false
			}
		}
		var val realtime.TurnDetectionConfig
		if json.Unmarshal(raw, &val) != nil || val.Type == "" || val.Validate(protocol, models) != nil {
			return nil, false
		}
		return val, true
	})
}
