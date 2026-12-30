package config

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// EditSetting takes a host-selected path, never a path supplied by a tool.
// A nil value removes just that override. Check the decoded delta as well as
// node positions, including for documents using flow style and quoted keys.
func EditSetting(raw []byte, path []string, value any) ([]byte, error) {
	d, err := parseModelDocument(raw)
	if err != nil || len(path) == 0 || !plainNode(d.root) {
		return nil, errModelFormat
	}
	var expected, actual map[string]any
	if d.root.Decode(&expected) != nil {
		return nil, errModelFormat
	}
	m := expected
	for _, k := range path[:len(path)-1] {
		if m[k] == nil {
			m[k] = map[string]any{}
		}
		child, ok := m[k].(map[string]any)
		if !ok {
			return nil, errModelFormat
		}
		m = child
	}
	key := path[len(path)-1]
	b, err := json.Marshal(value)
	if err != nil {
		return nil, errModelFormat
	}
	if value == nil {
		delete(m, key)
	} else {
		var v any
		if yaml.Unmarshal(b, &v) != nil {
			return nil, errModelFormat
		}
		m[key] = v
	}
	out, err := d.editSetting(d.root, path, b, value == nil)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(out, raw) {
		return raw, nil
	}
	if yaml.Unmarshal(out, &actual) != nil || !reflect.DeepEqual(actual, expected) {
		return nil, errModelFormat
	}
	return out, nil
}

func (d *modelDocument) editSetting(parent *yaml.Node, path []string, b []byte, reset bool) ([]byte, error) {
	if parent.Kind != yaml.MappingNode {
		return nil, errModelFormat
	}
	key := path[0]
	v := field(parent, key)
	if v == nil {
		if reset {
			return d.raw, nil
		}
		item := string(b)
		for i := len(path) - 1; i >= 0; i-- {
			if !plainModelID.MatchString(path[i]) {
				return nil, errModelFormat
			}
			item = path[i] + ": " + item
			if i > 0 {
				item = "{" + item + "}"
			}
		}
		return d.insert(parent, []string{item})
	}
	if len(path) > 1 {
		return d.editSetting(v, path[1:], b, reset)
	}
	var k *yaml.Node
	for i := 0; i < len(parent.Content); i += 2 {
		if parent.Content[i+1] == v {
			k = parent.Content[i]
			break
		}
	}
	if k == nil {
		return nil, errModelFormat
	}
	start := d.pos(v)
	end, err := d.end(v)
	if v.Style == yaml.LiteralStyle || v.Style == yaml.FoldedStyle {
		// JSON-in-YAML may use a block scalar. Keep its header comment and
		// stop at the first dedented line, excluding its preceding line break.
		end = start
		for end < len(d.raw) {
			nl := bytes.IndexByte(d.raw[end:], '\n')
			if nl < 0 {
				end = len(d.raw)
				break
			}
			end += nl
			line, _, _ := bytes.Cut(d.raw[end+1:], []byte("\n"))
			if len(bytes.TrimSpace(line)) != 0 && len(line)-len(bytes.TrimLeft(line, " ")) < k.Column {
				break
			}
			end++
		}
		if end > 0 && d.raw[end-1] == '\r' {
			end--
		}
		if v.LineComment != "" {
			b = append(b, []byte(" "+v.LineComment)...)
		}
		err = nil
	}
	if err != nil {
		return nil, err
	}
	if reset {
		start = d.pos(k)
		b = nil
		if parent.Style == yaml.FlowStyle {
			j := end
			for j < len(d.raw) && (d.raw[j] == ' ' || d.raw[j] == '\t') {
				j++
			}
			if j < len(d.raw) && d.raw[j] == ',' {
				end = j + 1
			}
		} else if len(parent.Content) == 2 {
			b = []byte("{}")
		} else if line := d.lines[k.Line-1]; len(bytes.TrimSpace(d.raw[line:start])) == 0 {
			if j := bytes.IndexByte(d.raw[end:], '\n'); j >= 0 && len(bytes.TrimSpace(d.raw[end:end+j])) == 0 {
				start, end = line, end+j+1
			}
		}
		if (v.Style == yaml.LiteralStyle || v.Style == yaml.FoldedStyle) && v.LineComment != "" {
			b = append(b, []byte(" "+v.LineComment+d.newline())...)
		}
	} else if v.Line > k.Line {
		// A nested block collection is replaced by a single flow value.
		if i := bytes.IndexByte(d.raw[d.pos(k):start], ':'); i >= 0 && len(bytes.TrimSpace(d.raw[d.pos(k)+i+1:start])) == 0 {
			start = d.pos(k) + i + 1
			b = append([]byte(" "), b...)
		}
	}
	return slices.Replace(slices.Clone(d.raw), start, end, b...), nil
}

func EditFeedSystem(raw []byte, current, key string, value any) ([]byte, error) {
	obj := map[string]json.RawMessage{}
	if strings.TrimSpace(current) != "" && json.Unmarshal([]byte(current), &obj) != nil {
		return nil, errModelFormat
	}
	for k := range obj {
		if strings.EqualFold(k, key) {
			delete(obj, k)
		}
	}
	if value != nil {
		b, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		obj[key] = b
	}
	var next any
	if len(obj) > 0 {
		b, err := json.Marshal(obj)
		if err != nil {
			return nil, err
		}
		next = string(b)
	}
	return EditSetting(raw, []string{"settings", "feed_system"}, next)
}
