package config

import (
	"errors"
	"slices"

	"gopkg.in/yaml.v3"
)

// RoleConfig is the persisted selection. Builtin keeps the independent base
// used by other roles when this seat has a separate assignment.
type RoleConfig struct {
	Runtime       string `yaml:"runtime,omitempty"`
	TextSelection `yaml:",inline"`
	Builtin       *TextSelection `yaml:"builtin,omitempty"`
}

func (r RoleConfig) split(name string) (TextSelection, Role, error) {
	v := r.TextSelection
	route := Role{Runtime: r.Runtime, Provider: v.Provider, Model: v.Model, Thinking: v.Thinking}
	base := TextSelection{}
	if r.Builtin != nil {
		base = *r.Builtin
	}
	switch name {
	case "speech", "call", "synthesis", "image", "video":
		if v.Thinking != "" || v.Timeout != "" || v.ImageInput || base.Thinking != "" || base.Timeout != "" || base.ImageInput {
			return base, route, routeFieldError("roles." + name)
		}
		if route.External() {
			if name != "image" || v != (TextSelection{}) {
				return base, route, routeFieldError("roles." + name)
			}
			return base, route, nil
		}
		if r.Builtin != nil {
			return base, route, routeFieldError("roles." + name + ".builtin")
		}
		return v, Role{Runtime: r.Runtime}, nil
	case "feed", "organize", FeedPlanning:
		if r.Builtin != nil || v.ImageInput || v.Timeout != "" {
			return base, route, routeFieldError("roles." + name)
		}
	case "main", "background", "summary", "browser":
		if r.Builtin == nil && v.Provider != "" && !route.External() {
			return v, Role{Runtime: r.Runtime}, nil
		}
		if v.ImageInput || v.Timeout != "" {
			return base, route, routeFieldError("roles." + name)
		}
	default:
		return base, route, routeFieldError("roles." + name)
	}
	if route.External() && v.Provider != "" {
		return base, route, routeFieldError("roles." + name + ".provider")
	}
	if v.Provider != "" && v.Model == "" {
		return base, route, routeFieldError("roles." + name + ".model")
	}
	return base, route, nil
}

// Project the single file mapping into driver defaults and route deltas.
// A plain provider selection is built-in even under an external parent.
func (c *Config) resolveSelections(entries map[string]RoleConfig) error {
	c.Roles = map[string]Role{}
	p := &c.Models
	text := map[string]*TextSelection{"main": &p.Main, "summary": &p.Summary, "background": &p.Background, "browser": &p.Browser}
	media := map[string]*ModelSelection{"image": &p.Image, "speech": &p.Speech, "call": &p.Call, "synthesis": &p.Synthesis, "video": &p.Video}
	for name, entry := range entries {
		base, route, err := entry.split(name)
		if err != nil {
			return err
		}
		if dest := text[name]; dest != nil {
			*dest = base
		}
		if dest := media[name]; dest != nil {
			*dest = ModelSelection{Provider: base.Provider, Model: base.Model}
		}
		if route != (Role{}) {
			c.Roles[name] = route
		}
	}
	for _, name := range TextRoleNames() {
		r := entries[name]
		if r.Provider != "" && r.Runtime == "" && c.ResolveRole(ParentRole(name)).External() {
			route := c.Roles[name]
			route.Runtime = "builtin"
			c.Roles[name] = route
		}
	}
	if err := c.validateTextModels(); err != nil {
		return err
	}
	return c.validateRuntimes()
}

func (c Config) BuiltinPath(name string) string {
	prefix := "roles." + name
	if c.Source(prefix+".builtin") != "default" {
		return prefix + ".builtin"
	}
	return prefix
}

// Decode a partial entry into its existing value. Directly unmarshalling a
// YAML map of structs would drop every field omitted by an environment edit.
func (l Loader) overlayRoles(entries map[string]RoleConfig, raw string) error {
	var changes map[string]yaml.Node
	if err := l.decodeConfig([]byte(raw), &changes); err != nil {
		return errors.New("invalid SPROUT_ROLES mapping")
	}
	for name, node := range changes {
		if err := validateRoleFields(&node, "roles."+name, false); err != nil {
			return err
		}
		item := entries[name]
		if err := node.Decode(&item); err != nil {
			return routeFieldError("roles." + name)
		}
		entries[name] = item
	}
	return nil
}

func validateRoleFields(entry *yaml.Node, path string, nested bool) error {
	if entry.Kind != yaml.MappingNode {
		return routeFieldError(path)
	}
	seen := map[string]bool{}
	for j := 0; j < len(entry.Content); j += 2 {
		key, v := entry.Content[j].Value, entry.Content[j+1]
		if seen[key] {
			return routeFieldError(path + "." + key)
		}
		seen[key] = true
		if key == "builtin" && !nested {
			if err := validateRoleFields(v, path+".builtin", true); err != nil {
				return err
			}
			continue
		}
		if key == "image_input" {
			if v.Tag != "!!bool" {
				return routeFieldError(path + "." + key)
			}
			continue
		}
		if !slices.Contains([]string{"provider", "model", "thinking", "timeout"}, key) && (key != "runtime" || nested) || v.Kind != yaml.ScalarNode || v.Tag != "!!str" {
			return routeFieldError(path + "." + key)
		}
	}
	return nil
}

func selectionFields(s TextSelection) []string {
	var fields []string
	for _, v := range [][2]string{{"provider", s.Provider}, {"model", s.Model}, {"thinking", string(s.Thinking)}, {"timeout", s.Timeout}} {
		if v[1] != "" {
			fields = append(fields, v[0]+": "+modelScalar(v[1], 0))
		}
	}
	if s.ImageInput {
		fields = append(fields, "image_input: true")
	}
	return fields
}
