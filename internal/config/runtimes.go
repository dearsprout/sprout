package config

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/llm"
	"gopkg.in/yaml.v3"
)

type Runtime struct {
	Type string `yaml:"type"`
	Path string `yaml:"path,omitempty"`
}
type Role struct {
	Provider string           `yaml:"provider,omitempty"`
	Runtime  string           `yaml:"runtime,omitempty"`
	Model    string           `yaml:"model,omitempty"`
	Thinking llm.ThinkingMode `yaml:"thinking,omitempty"`
}

func (r Role) External() bool { return r.Runtime != "" && r.Runtime != "builtin" }

// The two planning seats can retain the base summary when setup pins the
// main feed route. This is not a separately selectable runtime.
const FeedPlanning = "feed_planning"

var parents = map[string]string{FeedPlanning: "", "image": "", "main": "", "background": "main", "feed": "background", "organize": "background", "summary": "main", "browser": "background"}

func TextRoleNames() []string {
	return []string{"main", "background", "feed", "organize", "summary", "browser"}
}
func ParentRole(name string) string { return parents[name] }

// Only an external route propagates. Switching runtimes clears the inherited
// model and effort. A built-in role always starts from its own base selection.
func (c Config) ResolveRole(name string) Role {
	r := c.Roles[name]
	if parent := parents[name]; parent != "" {
		if p := c.ResolveRole(parent); p.External() && (r.Runtime == "" || r.Runtime == p.Runtime) {
			r.Runtime = p.Runtime
			if r.Model == "" {
				r.Model = p.Model
			}
			if r.Thinking == "" {
				r.Thinking = p.Thinking
			}
		}
	}
	return r
}

func (c Config) BuiltinRole(name string) TextSelection {
	base := name
	if name == FeedPlanning {
		base = "summary"
	}
	if name == "feed" || name == "organize" {
		base = "background"
	}
	v := c.Models.TextRole(base)
	if c.ResolveRole(name).External() {
		return v
	}
	r := c.Roles[name]
	if r.Model != "" {
		if r.Provider != "" {
			v.Provider = r.Provider
		}
		v.Model = r.Model
		v.ImageInput = false
	}
	if r.Thinking == llm.ThinkingDefault {
		v.Thinking = ""
	} else if r.Thinking != "" {
		v.Thinking = r.Thinking
	}
	return v
}

func (c Config) validateRuntimes() error {
	for name, r := range c.Runtimes {
		if !modelProviderID.MatchString(name) || name == "builtin" {
			return fmt.Errorf("runtimes.%s: invalid or reserved name", name)
		}
		if r.Type != "codex" && r.Type != "qoder" && r.Type != "antigravity" {
			return fmt.Errorf("runtimes.%s.type: expected codex, qoder or antigravity", name)
		}
		if r.Path != "" && (!filepath.IsAbs(r.Path) || strings.ContainsAny(r.Path, "\x00\n\r")) {
			return fmt.Errorf("runtimes.%s.path: expected absolute executable path", name)
		}
	}
	for _, name := range append(TextRoleNames(), "image", FeedPlanning) {
		if _, ok := c.Roles[name]; !ok {
			continue
		}
		r := c.ResolveRole(name)
		if name == FeedPlanning {
			if r != (Role{}) && (r != (Role{Runtime: "builtin"}) || c.Models.Summary.Provider == "" || c.Models.Summary.Model == "") {
				return fmt.Errorf("roles.feed_planning: expected the built-in summary")
			}
			continue
		}
		if name == "image" {
			if r.Model != "" || r.Thinking != "" {
				return fmt.Errorf("roles.image: only runtime may be specified")
			}
			if r.External() && c.Runtimes[r.Runtime].Type != "codex" {
				return fmt.Errorf("roles.image.runtime: expected a registered Codex runtime")
			}
			continue
		}
		if strings.TrimSpace(r.Model) != r.Model || strings.ContainsAny(r.Model, "\n\r\x00") {
			return fmt.Errorf("roles.%s.model: invalid name", name)
		}
		if r.External() {
			if _, ok := c.Runtimes[r.Runtime]; !ok {
				return fmt.Errorf("roles.%s.runtime: not registered", name)
			}
			if c.Runtimes[r.Runtime].Type != "codex" {
				// ACP identifiers are opaque. Check membership against the
				// selected CLI's catalog at open, not the built-in vocabulary.
				if r.Model == "" {
					return fmt.Errorf("roles.%s.model: missing model ID", name)
				}
				if strings.TrimSpace(string(r.Thinking)) != string(r.Thinking) || strings.ContainsAny(string(r.Thinking), "\x00\n\r") {
					return fmt.Errorf("roles.%s.thinking: invalid effort", name)
				}
				continue
			}
			if r.Model == "" || strings.ContainsAny(r.Model, "/ \t") {
				return fmt.Errorf("roles.%s.model: expected a Codex model ID", name)
			}
			switch r.Thinking {
			case "", "default", "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent":
			default:
				return fmt.Errorf("roles.%s.thinking: invalid Codex effort", name)
			}
		} else {
			if !r.Thinking.Valid() {
				return fmt.Errorf("roles.%s.thinking: expected default, enabled, low or disabled", name)
			}
			v := c.BuiltinRole(name)
			if (r.Model != "" || r.Runtime == "builtin" || r.Thinking != "") && (v.Provider == "" || v.Model == "") {
				return fmt.Errorf("roles.%s.model: missing built-in provider or model", name)
			}
		}
	}
	return nil
}

// Preserve the field path without reflecting scalar values into diagnostics.
type routeFieldError string

func (e routeFieldError) Error() string { return string(e) + ": invalid configuration field" }

func validateRouteFields(root *yaml.Node) error {
	for section, fields := range map[string][]string{"runtimes": {"type", "path"}, "roles": nil} {
		m := field(root, section)
		if m == nil {
			continue
		}
		if m.Kind != yaml.MappingNode {
			return routeFieldError(section)
		}
		seen := map[string]bool{}
		for i := 0; i < len(m.Content); i += 2 {
			name, entry := m.Content[i].Value, m.Content[i+1]
			path := section + "." + name
			if entry.Kind != yaml.MappingNode || seen[name] {
				return routeFieldError(path)
			}
			seen[name] = true
			if section == "roles" {
				if err := validateRoleFields(entry, path, false); err != nil {
					return err
				}
				continue
			}
			used := map[string]bool{}
			for j := 0; j < len(entry.Content); j += 2 {
				key, v := entry.Content[j].Value, entry.Content[j+1]
				if !slices.Contains(fields, key) || used[key] || v.Kind != yaml.ScalarNode || v.Tag != "!!str" {
					return routeFieldError(path + "." + key)
				}
				used[key] = true
			}
		}
	}
	return nil
}

// EditAssignment replaces one complete override. Keep named drivers available
// for pinned work and history cleanup after their last role moves away.
func EditAssignment(raw []byte, name string, role Role, register string, inherit bool) ([]byte, error) {
	if _, ok := parents[name]; !ok {
		return nil, errModelFormat
	}
	if register != "" {
		if !modelProviderID.MatchString(role.Runtime) || !slices.Contains([]string{"codex", "qoder", "antigravity"}, register) {
			return nil, errModelFormat
		}
		var err error
		raw, err = setRouteEntry(raw, "runtimes", role.Runtime, "{type: "+register+"}")
		if err != nil {
			return nil, err
		}
	}
	d, err := parseModelDocument(raw)
	if err != nil {
		return nil, err
	}
	var entry RoleConfig
	if n := field(field(d.root, "roles"), name); n != nil {
		if n.Decode(&entry) != nil {
			return nil, errModelFormat
		}
	}
	base, _, err := entry.split(name)
	if err != nil {
		return nil, err
	}
	var fields []string
	if role.Runtime != "" {
		fields = append(fields, "runtime: "+modelScalar(role.Runtime, 0))
	}
	fields = append(fields, selectionFields(TextSelection{Provider: role.Provider, Model: role.Model, Thinking: role.Thinking})...)
	if name != "feed" && name != "organize" && name != FeedPlanning {
		nested := role.External() || role.Model != "" || role.Thinking != "" || inherit
		if nested && (base != (TextSelection{}) || role.Provider != "") {
			fields = append(fields, "builtin: {"+strings.Join(selectionFields(base), ", ")+"}")
		} else if !nested {
			fields = append(fields, selectionFields(base)...)
		}
	}
	return setRouteEntry(raw, "roles", name, "{"+strings.Join(fields, ", ")+"}")
}

func setRouteEntry(raw []byte, section, name, value string) ([]byte, error) {
	d, err := parseModelDocument(raw)
	if err != nil || d.root.Kind != yaml.MappingNode || d.root.Anchor != "" {
		return nil, errModelFormat
	}
	item := name + ": " + value
	entries := field(d.root, section)
	if entries == nil {
		return d.insert(d.root, []string{section + ": {" + item + "}"})
	}
	if entries.Kind != yaml.MappingNode || !plainNode(entries) {
		return nil, errModelFormat
	}
	entry := field(entries, name)
	if entry == nil {
		return d.insert(entries, []string{item})
	}
	if section == "runtimes" || entry.Kind != yaml.MappingNode {
		return nil, errModelFormat
	}
	end, err := d.end(entry)
	if err != nil {
		return nil, err
	}
	return slices.Replace(slices.Clone(raw), d.pos(entry), end, []byte(value)...), nil
}
