package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// FileRevision is opaque and fits exactly in both JSON numbers and JS integers.
func FileRevision(raw []byte) int64 {
	digest := sha256.Sum256(raw)
	return int64(binary.BigEndian.Uint64(digest[:8]) >> 12)
}

type replacement struct {
	start, end int
	text       string
}

var errModelFormat = errors.New("无法安全定位岗位配置，请使用普通映射和单行标量")
var plainModelID = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./-]*$`)

func modelScalar(value string, style yaml.Style) string {
	if style == yaml.SingleQuotedStyle {
		return "'" + strings.ReplaceAll(value, "'", "''") + "'"
	}
	if style == 0 && plainModelID.MatchString(value) {
		var n yaml.Node
		if yaml.Unmarshal([]byte(value), &n) == nil && len(n.Content) == 1 && n.Content[0].Tag == "!!str" {
			return value
		}
	}
	b, _ := json.Marshal(value)
	return string(b)
}

func field(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// EditModel uses YAML node positions for identity only. Re-encoding a document
// would normalize comments, quoting and layout even far from the target role.
func EditModel(raw []byte, role, provider, model string, omit ...string) ([]byte, error) {
	// Adjacent fields in a flow mapping can share a comma. Recompute positions
	// after each removal to preserve the surrounding byte ranges.
	if len(omit) == 0 {
		return editModel(raw, role, provider, model, "")
	}
	var err error
	for _, key := range omit {
		if key != "thinking" && key != "image_input" {
			return nil, errModelFormat
		}
		raw, err = editModel(raw, role, provider, model, key)
		if err != nil {
			return nil, err
		}
	}
	return raw, nil
}

func editModel(raw []byte, role, provider, model, omit string) ([]byte, error) {
	doc, err := parseModelDocument(raw)
	if err != nil {
		return nil, err
	}
	roles := field(doc.root, "roles")
	if roles == nil && doc.root.Kind == yaml.MappingNode && plainNode(doc.root) {
		item := fmt.Sprintf("roles: {%s: {provider: %s, model: %s}}", modelScalar(role, 0), modelScalar(provider, 0), modelScalar(model, 0))
		return doc.insert(doc.root, []string{item})
	}
	if roles == nil || roles.Kind != yaml.MappingNode || roles.Anchor != "" {
		return nil, errModelFormat
	}
	lines, pos := doc.lines, doc.pos
	m := field(roles, role)
	if m == nil {
		// An omitted optional role may inherit its effective route until first edit.
		item := fmt.Sprintf("%s: {provider: %s, model: %s}", role, modelScalar(provider, 0), modelScalar(model, 0))
		if roles.Style == yaml.FlowStyle {
			at := pos(roles) + 1
			if len(roles.Content) > 0 {
				item += ", "
			}
			return slices.Insert(raw, at, []byte(item)...), nil
		}
		if len(roles.Content) == 0 {
			return nil, errModelFormat
		}
		sep := "\n"
		if bytes.Contains(raw, []byte("\r\n")) {
			sep = "\r\n"
		}
		at := lines[roles.Content[0].Line-1]
		return slices.Insert(raw, at, []byte(strings.Repeat(" ", roles.Content[0].Column-1)+item+sep)...), nil
	}
	if m.Kind != yaml.MappingNode || m.Anchor != "" {
		return nil, errModelFormat
	}
	if nested := field(m, "builtin"); nested != nil {
		m = nested
	} else if field(m, "provider") == nil && (field(m, "model") != nil || field(m, "thinking") != nil || field(m, "runtime") != nil && field(m, "runtime").Value != "builtin") {
		return doc.insert(m, []string{fmt.Sprintf("builtin: {provider: %s, model: %s}", modelScalar(provider, 0), modelScalar(model, 0))})
	}
	if m.Kind == yaml.MappingNode && field(m, "provider") == nil && field(m, "model") == nil {
		return doc.insert(m, []string{"provider: " + modelScalar(provider, 0), "model: " + modelScalar(model, 0)})
	}
	if m.Kind != yaml.MappingNode || m.Anchor != "" || field(m, "provider") == nil || field(m, "model") == nil {
		return nil, errModelFormat
	}
	var edits []replacement
	for i := 0; i < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		if k.Value != "provider" && k.Value != "model" && k.Value != omit {
			continue
		}
		if v.Kind != yaml.ScalarNode || v.Anchor != "" || k.Line != v.Line || v.Style & ^(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle) != 0 {
			return nil, errModelFormat
		}
		start := pos(v)
		end, err := doc.scalarEnd(v)
		if err != nil {
			return nil, err
		}
		if k.Value == omit {
			start = pos(k)
			if m.Style == yaml.FlowStyle {
				// Remove exactly one comma. Keep any adjoining comments and line breaks.
				j := end
				for j < len(raw) && (raw[j] == ' ' || raw[j] == '\t') {
					j++
				}
				if j < len(raw) && raw[j] == ',' {
					end = j + 1
					for end < len(raw) && raw[end] == ' ' {
						end++
					}
				} else {
					j = start - 1
					for j >= 0 && (raw[j] == ' ' || raw[j] == '\t' || raw[j] == '\r' || raw[j] == '\n') {
						j--
					}
					if j < 0 || raw[j] != ',' {
						return nil, errModelFormat
					}
					start = j
				}
			} else {
				j := end
				for j < len(raw) && (raw[j] == ' ' || raw[j] == '\t' || raw[j] == '\r') {
					j++
				}
				if j == len(raw) || raw[j] == '\n' {
					start = lines[k.Line-1]
					end = min(j+1, len(raw))
				}
			}
			edits = append(edits, replacement{start, end, ""})
			continue
		}
		value := model
		if k.Value == "provider" {
			value = provider
		}
		if v.Value != value {
			edits = append(edits, replacement{start, end, modelScalar(value, v.Style)})
		}
	}
	out := slices.Clone(raw)
	for _, e := range slices.Backward(edits) {
		out = slices.Replace(out, e.start, e.end, []byte(e.text)...)
	}
	return out, nil
}

type modelDocument struct {
	raw   []byte
	lines []int
	root  *yaml.Node
}

func parseModelDocument(raw []byte) (*modelDocument, error) {
	var doc yaml.Node
	if yaml.Unmarshal(raw, &doc) != nil || len(doc.Content) != 1 {
		return nil, errModelFormat
	}
	// The parser also recognizes several non-LF line separators. Refuse
	// those layouts instead of addressing a different byte range.
	if bytes.ContainsAny(raw, "\u0085\u2028\u2029") {
		return nil, errModelFormat
	}
	lines := []int{0}
	for i, b := range raw {
		if b == '\r' && (i+1 == len(raw) || raw[i+1] != '\n') {
			return nil, errModelFormat
		}
		if b == '\n' {
			lines = append(lines, i+1)
		}
	}
	return &modelDocument{raw, lines, doc.Content[0]}, nil
}

func (d *modelDocument) pos(n *yaml.Node) int {
	raw, lines := d.raw, d.lines
	start := lines[n.Line-1]
	if start == 0 && bytes.HasPrefix(raw, []byte("\xef\xbb\xbf")) {
		start += 3
	}
	for i := 1; i < n.Column; i++ {
		_, size := utf8.DecodeRune(raw[start:])
		start += size
	}
	return start
}

func (d *modelDocument) scalarEnd(v *yaml.Node) (int, error) {
	if v.Kind != yaml.ScalarNode || v.Anchor != "" || v.Style & ^(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle) != 0 {
		return 0, errModelFormat
	}
	raw, pos := d.raw, d.pos
	start := pos(v)
	end := start + len(v.Value)
	if v.Style != 0 {
		quote := raw[start]
		closed := false
		end = start + 1
		for ; end < len(raw) && raw[end] != '\n'; end++ {
			if quote == '"' && raw[end] == '\\' {
				end++
				continue
			}
			if raw[end] != quote {
				continue
			}
			if quote == '\'' && end+1 < len(raw) && raw[end+1] == quote {
				end++
				continue
			}
			end++
			closed = true
			break
		}
		if !closed {
			return 0, errModelFormat
		}
	} else if end > len(raw) || string(raw[start:end]) != v.Value {
		return 0, errModelFormat
	}
	if end > len(raw) {
		return 0, errModelFormat
	}

	return end, nil
}
