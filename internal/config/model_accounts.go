package config

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

var errProviderLayout = errors.New("无法安全编辑模型连接，请使用普通映射和单行标量")

// ProviderEntry describes only fields that can be created by the settings UI.
type ProviderEntry struct {
	ID, Name, Protocol, BaseURL, APIKey, Voice string
	Models                                     []string
}

func (p ProviderEntry) mapping() string {
	fields := []string{"name: " + modelScalar(p.Name, 0), "protocol: " + modelScalar(p.Protocol, 0), "base_url: " + modelScalar(p.BaseURL, 0), "api_key: " + modelScalar(p.APIKey, yaml.DoubleQuotedStyle)}
	if p.Voice != "" {
		fields = append(fields, "voice: "+modelScalar(p.Voice, 0))
	}
	if len(p.Models) > 0 {
		var models []string
		for _, m := range p.Models {
			models = append(models, "{name: "+modelScalar(m, 0)+"}")
		}
		fields = append(fields, "models: ["+strings.Join(models, ", ")+"]")
	}
	return fmt.Sprintf("%s: {%s}", p.ID, strings.Join(fields, ", "))
}

func plainNode(n *yaml.Node) bool {
	if n.Anchor != "" || n.Kind == yaml.AliasNode || n.Style&yaml.TaggedStyle != 0 {
		return false
	}
	for _, v := range n.Content {
		if !plainNode(v) {
			return false
		}
	}
	return true
}

// EditProviders changes a single group in memory. The caller validates the entire
// candidate and publishes it once, even when several credentials change.
func EditProviders(raw []byte, add []ProviderEntry, ids []string, key *string) ([]byte, error) {
	d, err := parseModelDocument(raw)
	if err != nil || d.root.Kind != yaml.MappingNode || d.root.Anchor != "" {
		return nil, errProviderLayout
	}
	providers := field(d.root, "model_providers")
	if providers != nil && (providers.Kind != yaml.MappingNode || !plainNode(providers)) {
		return nil, errProviderLayout
	}
	if len(add) > 0 {
		var items []string
		for _, p := range add {
			if !modelProviderID.MatchString(p.ID) || field(providers, p.ID) != nil {
				return nil, errProviderLayout
			}
			items = append(items, p.mapping())
		}
		if providers == nil {
			return d.insert(d.root, []string{"model_providers: {" + strings.Join(items, ", ") + "}"})
		}
		return d.insert(providers, items)
	}
	if providers == nil || len(ids) == 0 {
		return nil, errProviderLayout
	}
	var edits []replacement
	for i := 0; i < len(providers.Content); i += 2 {
		k, m := providers.Content[i], providers.Content[i+1]
		if !slices.Contains(ids, k.Value) {
			continue
		}
		if m.Kind != yaml.MappingNode {
			return nil, errProviderLayout
		}
		if key == nil {
			e, err := d.removeProvider(providers, k, m)
			if err != nil {
				return nil, err
			}
			edits = append(edits, e)
			continue
		}
		v := field(m, "api_key")
		if v == nil {
			e, err := d.insertion(m, []string{"api_key: " + modelScalar(*key, yaml.DoubleQuotedStyle)})
			if err != nil {
				return nil, err
			}
			edits = append(edits, e)
			continue
		}
		end, err := d.scalarEnd(v)
		if err != nil {
			return nil, errProviderLayout
		}
		edits = append(edits, replacement{d.pos(v), end, modelScalar(*key, v.Style)})
	}
	if len(edits) != len(ids) {
		return nil, errProviderLayout
	}
	// A block mapping cannot be left null when the last group is removed.
	if key == nil && len(ids)*2 == len(providers.Content) && providers.Style != yaml.FlowStyle {
		edits[0].text = strings.Repeat(" ", providers.Content[0].Column-1) + "{}" + d.newline()
	}
	out := slices.Clone(raw)
	for _, e := range slices.Backward(edits) {
		out = slices.Replace(out, e.start, e.end, []byte(e.text)...)
	}
	return out, nil
}

func (d *modelDocument) newline() string {
	if bytes.Contains(d.raw, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

func (d *modelDocument) insert(m *yaml.Node, items []string) ([]byte, error) {
	e, err := d.insertion(m, items)
	if err != nil {
		return nil, err
	}
	return slices.Insert(slices.Clone(d.raw), e.start, []byte(e.text)...), nil
}

func (d *modelDocument) insertion(m *yaml.Node, items []string) (replacement, error) {
	if m.Style == yaml.FlowStyle {
		at := d.pos(m) + 1
		value := strings.Join(items, ", ")
		if len(m.Content) > 0 {
			value += ", "
		}
		return replacement{at, at, value}, nil
	}
	if len(m.Content) == 0 {
		return replacement{}, errProviderLayout
	}
	at := d.lines[m.Content[0].Line-1]
	if at == 0 && bytes.HasPrefix(d.raw, []byte("\xef\xbb\xbf")) {
		at = 3
	}
	indent := strings.Repeat(" ", m.Content[0].Column-1)
	return replacement{at, at, indent + strings.Join(items, d.newline()+indent) + d.newline()}, nil
}

// Locate the final token from node positions, including nested flow collections.
// Ambiguous layouts fail closed instead of guessing the start of the next entry.
func (d *modelDocument) end(n *yaml.Node) (int, error) {
	if n.Kind == yaml.ScalarNode {
		return d.scalarEnd(n)
	}
	at := d.pos(n) + 1
	if len(n.Content) > 0 {
		var err error
		at, err = d.end(n.Content[len(n.Content)-1])
		if err != nil {
			return 0, errProviderLayout
		}
	}
	if n.Style != yaml.FlowStyle {
		return at, nil
	}
	for at < len(d.raw) && bytes.IndexByte([]byte(" \r\n\t,"), d.raw[at]) >= 0 {
		at++
	}
	if at >= len(d.raw) || d.raw[at] != '}' && d.raw[at] != ']' {
		return 0, errProviderLayout
	}
	return at + 1, nil
}

func (d *modelDocument) removeProvider(providers, k, m *yaml.Node) (replacement, error) {
	end, err := d.end(m)
	if err != nil {
		return replacement{}, errProviderLayout
	}
	start := d.pos(k)
	if providers.Style == yaml.FlowStyle {
		for end < len(d.raw) && strings.ContainsRune(" \t", rune(d.raw[end])) {
			end++
		}
		// A trailing comma is valid YAML. Each entry owns only its following separator.
		if end < len(d.raw) && d.raw[end] == ',' {
			end++
		}
		return replacement{start, end, ""}, nil
	}
	line := d.lines[k.Line-1]
	if len(bytes.TrimSpace(d.raw[line:start])) != 0 {
		return replacement{}, errProviderLayout
	}
	for end < len(d.raw) && d.raw[end] != '\n' {
		end++
	}
	return replacement{line, min(end+1, len(d.raw)), ""}, nil
}
