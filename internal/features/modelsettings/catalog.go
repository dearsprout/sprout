package modelsettings

import (
	_ "embed"
	"encoding/json"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

//go:embed vendors.json
var catalogJSON string

type vendorSpec struct {
	Vendor
	Console      string
	Hosts        []string
	Directory    string
	Templates    []Connection
	Builtin      []string
	Presets      map[data.Role][]string
	Rules        []usageRule
	Capabilities map[string]llm.ModelSpec
}

// Rules are ordered. Non-text families need an explicit compatible wire protocol.
// A component prefix covers versioned families such as gpt-4o-mini-transcribe.
type usageRule struct {
	Use, Protocol               string
	Names, Prefixes, Components []string
}

var catalog = loadCatalog()

func loadCatalog() []vendorSpec {
	var vendors []vendorSpec
	dec := json.NewDecoder(strings.NewReader(catalogJSON))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&vendors); err != nil {
		panic(err)
	}
	for _, v := range vendors {
		if !v.validPresets() {
			panic("invalid role presets for " + v.ID)
		}
		if v.Directory != "" {
			u, err := url.Parse(v.Directory)
			if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !slices.Contains(v.Hosts, u.Host) {
				panic("invalid model directory origin for " + v.ID)
			}
		}
	}
	return vendors
}

func vendorFor(base string) vendorSpec {
	u, err := url.Parse(base)
	if err == nil {
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		for _, v := range catalog {
			if slices.Contains(v.Hosts, host) {
				return v
			}
		}
		ip, _ := netip.ParseAddr(host)
		if host == "localhost" || ip.IsLoopback() {
			return catalog[len(catalog)-2]
		}
	}
	return catalog[len(catalog)-1]
}

func IsPreset(base string) bool { return len(vendorFor(base).Hosts) > 0 }

// PublicProvider maps only known endpoints. User-defined proxies keep their own declarations.
func PublicProvider(base string) string {
	switch vendorFor(base).ID {
	case "bailian_token_plan":
		return "alibaba-token-plan-cn"
	case "bailian":
		return "alibaba-cn"
	case "openai":
		return "openai"
	case "minimax":
		return "minimax-cn"
	}
	return ""
}

func HasPresetCapabilities(base, name string) bool {
	_, ok := vendorFor(base).Capabilities[name]
	return ok
}

// PresetSpec never treats discovery as an allowlist. Unknown models get only
// the runtime's default text input and default thinking mode.
func PresetSpec(base, name string) (llm.ModelSpec, bool) {
	v := vendorFor(base)
	if len(v.Hosts) == 0 {
		return llm.ModelSpec{}, false
	}
	m := v.Capabilities[name]
	m.Name = name
	m.Inputs = slices.Clone(m.Inputs)
	m.Thinking = slices.Clone(m.Thinking)
	if len(m.Inputs) == 0 {
		m.Inputs = []llm.Modality{"text"}
	}
	if len(m.Thinking) == 0 {
		m.Thinking = []llm.ThinkingMode{"default"}
	}
	return m, true
}

func (r usageRule) matches(id string) bool {
	if slices.Contains(r.Names, id) {
		return true
	}
	for _, prefix := range r.Prefixes {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}
	if len(r.Components) > 0 {
		for _, part := range strings.FieldsFunc(strings.ToLower(id), func(r rune) bool { return r == '-' || r == '_' || r == '/' || r == '.' || r == ':' }) {
			for _, prefix := range r.Components {
				if strings.HasPrefix(part, prefix) {
					return true
				}
			}
		}
	}
	return false
}

func (v vendorSpec) accepts(protocol, id string) bool {
	if len(v.Hosts) == 0 {
		return true
	}
	text := protocol == "chat_completions" || protocol == "responses"
	for _, rule := range v.Rules {
		if rule.matches(id) {
			if rule.Use == "text" {
				return text
			}
			return rule.Use != "other" && rule.Protocol != "" && rule.Protocol == protocol
		}
	}
	return text
}

func ProviderRoles(protocol string) []data.Role {
	switch protocol {
	case "chat_completions", "responses":
		return []data.Role{data.Main, data.Background, data.Summary, data.Browser}
	case "bailian-token-plan-realtime", "dashscope-omni", "openai-realtime":
		return []data.Role{data.Call}
	case "bailian-token-plan-asr", "dashscope-asr", "openai-asr":
		return []data.Role{data.Speech}
	case "bailian-token-plan-tts":
		return []data.Role{data.Synthesis}
	case "image_generation", "bailian-token-plan-image":
		return []data.Role{data.Image}
	case "video_generation", "bailian-token-plan-video":
		return []data.Role{data.Video}
	}
	return nil
}

func (v vendorSpec) validPresets() bool {
	if len(v.Templates) == 0 {
		return len(v.Presets) == 0
	}
	for _, p := range v.Templates {
		for _, role := range ProviderRoles(p.Protocol) {
			if len(v.Presets[role]) == 0 {
				return false
			}
		}
	}
	for role, names := range v.Presets {
		if len(names) == 0 {
			return false
		}
		for i, name := range names {
			if !slices.Contains(v.Builtin, name) || slices.Contains(names[:i], name) || !slices.ContainsFunc(v.Templates, func(c Connection) bool {
				return slices.Contains(ProviderRoles(c.Protocol), role) && v.accepts(c.Protocol, name)
			}) {
				return false
			}
		}
	}
	return true
}

func (c Configuration) presets(add []Connection, probe *directory) map[data.Role]data.Selection {
	selected := map[data.Role]data.Selection{}
	for _, p := range add {
		v := vendorFor(p.BaseURL)
		for _, role := range ProviderRoles(p.Protocol) {
			if c.vacant(role) {
				if name := v.preset(role, p, probe); name != "" {
					selected[role] = data.Selection{ProviderID: p.ID, ModelID: name}
				}
			}
		}
	}
	return selected
}

func (v vendorSpec) preset(role data.Role, p Connection, probe *directory) string {
	if len(v.Hosts) == 0 {
		if len(p.Models) > 0 {
			return p.Models[0]
		}
		if probe != nil {
			for _, id := range probe.ids {
				if validString(id) && !slices.ContainsFunc(catalog, func(spec vendorSpec) bool { return !spec.accepts(p.Protocol, id) }) {
					return id
				}
			}
		}
		return ""
	}
	names := v.Presets[role]
	for _, name := range names {
		if !v.accepts(p.Protocol, name) {
			continue
		}
		if probe == nil || probe.failure != "" || slices.Contains(probe.ids, name) {
			return name
		}
	}
	// Dedicated media endpoints need not appear in the text directory.
	if (role == data.Image || role == data.Video) && len(names) > 0 && v.accepts(p.Protocol, names[0]) {
		return names[0]
	}
	return ""
}

func (c Configuration) vacant(role data.Role) bool {
	for _, a := range c.Assignments {
		if a.ID == role && (a.Effective.Runtime != "builtin" || a.Effective.ModelID != "" || a.Effective.ProviderID != "") {
			return false
		}
	}
	return slices.ContainsFunc(c.Roles, func(r RoleStatus) bool { return r.ID == role && r.ProviderID == "" && r.ModelID == "" })
}
