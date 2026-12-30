package main

import (
	"fmt"
	"go/types"
	"reflect"
	"slices"
	"strings"
	"unicode"
)

type ref struct{ ts, swift string }

func (r ref) nullable() ref {
	if !strings.HasSuffix(r.ts, " | null") && r.ts != "JSONValue" {
		r.ts += " | null"
	}
	if !strings.HasSuffix(r.swift, "?") && r.swift != "JSONValue" {
		r.swift += "?"
	}
	return r
}

type field struct {
	key      string
	typ      ref
	optional bool
	depth    int
	tagged   bool
}
type schema struct {
	records map[string][]field
	names   map[string]string
}

func newSchema() *schema {
	return &schema{records: map[string][]field{}, names: map[string]string{}}
}

func title(s string) string {
	var result strings.Builder
	upper := true
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			upper = true
			continue
		}
		if upper {
			r = unicode.ToUpper(r)
			upper = false
		}
		result.WriteRune(r)
	}
	return result.String()
}
func typeName(t *types.Named) string {
	n := title(t.Obj().Name())
	// Client names are scoped by import path. Many domains share package
	// names such as contract and api.
	pkg := strings.TrimPrefix(t.Obj().Pkg().Path(), "github.com/dearsprout/sprout/internal/")
	prefix := map[string]string{
		"transport/channels":              "Channel",
		"capabilities/browser":            "Browser",
		"capabilities/browser/contract":   "Browser",
		"capabilities/connector":          "Connector",
		"capabilities/sandbox/files":      "File",
		"capabilities/skill":              "Skill",
		"features/activity/contract":      "Activity",
		"features/alarms/contract":        "Alarm",
		"features/browser":                "Browser",
		"features/connectors/api":         "Connector",
		"features/apps/dynamic/contract":  "Dynamic",
		"features/feed/contract":          "Feed",
		"features/ideas/contract":         "Idea",
		"features/identity/contract":      "Identity",
		"features/modelsettings":          "Model",
		"features/modelsettings/contract": "Model",
		"features/notifications/contract": "Notification",
		"features/skins":                  "Skin",
		"features/voice":                  "Voice",
		"features/voice/contract":         "Voice",
		"features/widgets/contract":       "Widget",
		"features/workspace/api":          "File",
	}[pkg]
	if pkg == "features/modelsettings" && n == "Usage" {
		return "ModelUsageSummary"
	}
	if pkg == "security/review/permission" && n == "Entry" {
		return "PermissionEntry"
	}
	if pkg == "features/goals/contract" && !strings.Contains(n, "Goal") {
		prefix = "Goal"
	}
	if pkg == "features/chat/contract" && n == "Event" {
		prefix = "Chat"
	}
	if strings.HasPrefix(n, prefix) {
		return n
	}
	return prefix + n
}
func (s *schema) resolve(t types.Type, hint string, present bool) ref {
	t = types.Unalias(t)
	var r ref
	switch t.String() {
	case "time.Time":
		return ref{"string", "String"}
	case "encoding/json.RawMessage", "encoding/json/jsontext.Value":
		return ref{"JSONValue", "JSONValue"}
	case "encoding/json.Number":
		return ref{"number", "Double"}
	}
	switch u := t.Underlying().(type) {
	case *types.Pointer:
		r = s.resolve(u.Elem(), hint, false)
		if !present {
			r = r.nullable()
		}
	case *types.Struct:
		return s.record(t, u, hint)
	case *types.Interface:
		return ref{"JSONValue", "JSONValue"}
	case *types.Map:
		v := s.resolve(u.Elem(), hint+"Value", false)
		r = ref{"Record<string, " + v.ts + ">", "[String: " + v.swift + "]"}
		if !present {
			r = r.nullable()
		}
	case *types.Slice:
		if types.Identical(u.Elem(), types.Typ[types.Byte]) {
			r = ref{"string", "String"}
			if !present {
				r = r.nullable()
			}
		} else {
			elem := s.resolve(u.Elem(), hint+"Item", false)
			r = ref{"Array<" + elem.ts + ">", "[" + elem.swift + "]"}
		}
	case *types.Array:
		elem := s.resolve(u.Elem(), hint+"Item", false)
		r = ref{"Array<" + elem.ts + ">", "[" + elem.swift + "]"}
	case *types.Basic:
		switch {
		case u.Info()&types.IsBoolean != 0:
			r = ref{"boolean", "Bool"}
		case u.Info()&types.IsString != 0:
			r = ref{"string", "String"}
		case u.Info()&types.IsFloat != 0:
			r = ref{"number", "Double"}
		case u.Info()&types.IsUnsigned != 0:
			r = ref{"number", "UInt64"}
		case u.Info()&types.IsInteger != 0:
			r = ref{"number", "Int"}
		case u.Kind() == types.UntypedNil:
			r = ref{"null", "JSONValue"}
		default:
			panic("unsupported primitive " + t.String())
		}
	default:
		panic("unsupported wire type " + t.String())
	}
	return r
}

func (s *schema) record(t types.Type, u *types.Struct, hint string) ref {
	name := title(hint)
	key := name + ":" + t.String()
	if n, ok := t.(*types.Named); ok {
		name = typeName(n)
		key = t.String()
	}
	if old, ok := s.names[key]; ok {
		return ref{old, old}
	}
	base := name
	for i := 2; ; i++ {
		if _, exists := s.records[name]; !exists {
			break
		}
		name = fmt.Sprintf("%s%d", base, i)
	}
	s.names[key] = name
	s.records[name] = nil
	fields := s.fields(u, name, 0, false)
	s.records[name] = dominant(fields)
	return ref{name, name}
}

// Follow encoding/json promotion. An embedded pointer may remove every
// promoted key. omitempty does not remove a non-pointer struct or time.Time.
func (s *schema) fields(st *types.Struct, parent string, depth int, maybe bool) []field {
	var out []field
	for i := 0; i < st.NumFields(); i++ {
		v := st.Field(i)
		raw := reflect.StructTag(st.Tag(i)).Get("json")
		if raw == "-" {
			continue
		}
		key, opts, _ := strings.Cut(raw, ",")
		options := strings.Split(opts, ",")
		t := v.Type()
		if v.Embedded() && key == "" {
			nested := t
			ptr, indirect := t.Underlying().(*types.Pointer)
			if indirect {
				nested = ptr.Elem()
			}
			if u, ok := nested.Underlying().(*types.Struct); ok {
				out = append(out, s.fields(u, parent, depth+1, maybe || indirect)...)
				continue
			}
		}
		if !v.Exported() {
			continue
		}
		tagged := key != ""
		if key == "" {
			key = v.Name()
		}
		omit := slices.Contains(options, "omitzero")
		if slices.Contains(options, "omitempty") {
			switch u := t.Underlying().(type) {
			case *types.Struct:
			case *types.Array:
				omit = omit || u.Len() == 0
			default:
				omit = true
			}
		}
		r := s.resolve(t, parent+title(key), omit)
		if reflect.StructTag(st.Tag(i)).Get("wire") == "nullable" {
			r = r.nullable()
		}
		if slices.Contains(options, "string") {
			r = ref{"string", "String"}
		}
		out = append(out, field{key, r, maybe || omit, depth, tagged})
	}
	return out
}
func dominant(fields []field) []field {
	best := map[string]int{}
	tied := map[string]bool{}
	for i, f := range fields {
		j, ok := best[f.key]
		if !ok || f.depth < fields[j].depth || f.depth == fields[j].depth && f.tagged && !fields[j].tagged {
			best[f.key] = i
			tied[f.key] = false
		} else if f.depth == fields[j].depth && f.tagged == fields[j].tagged {
			tied[f.key] = true
		}
	}
	var out []field
	for i, f := range fields {
		if best[f.key] == i && !tied[f.key] {
			out = append(out, f)
		}
	}
	return out
}
