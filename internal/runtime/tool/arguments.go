package tool

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

type Arguments map[string]json.RawMessage
type Field struct {
	Name, Kind        string
	Alias             string
	Positive          bool
	Required, Literal bool
	MaxBytes          int // Optional per-string limit. Zero keeps the standard 64 KiB cap.
	Schema            map[string]any
}

type InputError string

func (e InputError) Error() string { return string(e) }

func DecodeArguments(raw string, limit int) (Arguments, error) {
	if raw == "" {
		raw = "{}"
	}
	var a Arguments
	if len(raw) > limit {
		return nil, InputError("tool arguments exceed the size limit")
	}
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			return nil, InputError(fmt.Sprintf("invalid tool arguments JSON at byte %d: %s; return exactly one object with no trailing data", syntax.Offset, syntax.Error()))
		}
		return nil, InputError("tool arguments must be a JSON object")
	}
	if a == nil {
		return nil, InputError("tool arguments must be a JSON object, not null")
	}
	return a, nil
}

func ValidateArguments(fields []Field, a Arguments) (Arguments, error) {
	checked := 0
	for _, f := range fields {
		value, ok := a[f.Name]
		if f.Alias != "" && a.Has(f.Alias) {
			if ok {
				return nil, InputError("conflicting " + f.Name)
			}
			a = maps.Clone(a)
			value = a[f.Alias]
			ok = true
			a[f.Name] = value
			delete(a, f.Alias)
		}
		if !ok {
			if f.Required {
				return nil, InputError("missing " + f.Name)
			}
			continue
		}
		checked++
		if f.Positive && a.Integer(f.Name) < 1 {
			return nil, InputError(f.Name + " must be positive")
		}
		valid := false
		switch f.Kind {
		case "string", "nullable_string":
			if f.Kind == "nullable_string" && string(value) == "null" {
				valid = true
				break
			}
			var v *string
			limit := f.MaxBytes
			if limit <= 0 {
				limit = 64 << 10
			}
			valid = json.Unmarshal(value, &v) == nil && v != nil && len(*v) <= limit
			if valid && f.Required && !f.Literal {
				valid = strings.TrimSpace(*v) != ""
			}
		case "integer":
			var v *int64
			valid = json.Unmarshal(value, &v) == nil && v != nil
		case "boolean":
			var v *bool
			valid = json.Unmarshal(value, &v) == nil && v != nil
		case "json":
			valid = f.Schema != nil && json.Valid(value)
		case "object":
			var v map[string]json.RawMessage
			valid = json.Unmarshal(value, &v) == nil && v != nil
		case "string_array":
			var v []string
			valid = json.Unmarshal(value, &v) == nil && v != nil
		case "number_array":
			var v []*float64
			valid = json.Unmarshal(value, &v) == nil && v != nil && !slices.Contains(v, nil)
		case "integer_array":
			var v []int
			valid = json.Unmarshal(value, &v) == nil && v != nil
		case "object_array":
			var v []map[string]json.RawMessage
			valid = json.Unmarshal(value, &v) == nil && v != nil
		}
		if !valid {
			return nil, InputError(fmt.Sprintf("invalid %s", f.Name))
		}
	}
	if checked != len(a) {
		return nil, InputError("unexpected tool parameters")
	}
	return a, nil
}

// ArgumentHint uses the public declaration, without echoing argument values.
func ArgumentHint(parameters json.RawMessage, raw, message string) string {
	var schema struct {
		Properties           map[string]json.RawMessage
		Required             []string
		AdditionalProperties json.RawMessage
	}
	if json.Unmarshal(parameters, &schema) != nil || schema.Properties == nil {
		return message
	}
	var args Arguments
	if string(schema.AdditionalProperties) == "false" && len(raw) <= MaxToolArguments && json.Unmarshal([]byte(raw), &args) == nil {
		for _, key := range slices.Sorted(maps.Keys(args)) {
			if _, ok := schema.Properties[key]; !ok {
				message += fmt.Sprintf(". Unknown field %.64q", key)
				break
			}
		}
	}
	return fmt.Sprintf("%s. Accepted fields: %v. Required fields: %v.", message, slices.Sorted(maps.Keys(schema.Properties)), schema.Required)
}
