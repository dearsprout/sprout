package tool

import (
	"encoding/json"
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func Required(name string) Field { return Field{Name: name, Kind: "string", Required: true} }

func Optional(name string) Field { return Field{Name: name, Kind: "string"} }

func RequiredLiteral(name string) Field {
	return Field{Name: name, Kind: "string", Required: true, Literal: true}
}

func (a Arguments) Text(key string) string {
	var result string
	// The registry validates each argument before calling a handler.
	_ = json.Unmarshal(a[key], &result)
	return result
}

func (a Arguments) Integer(key string) int64 {
	var result int64
	_ = json.Unmarshal(a[key], &result)
	return result
}

func (a Arguments) Boolean(key string) bool {
	var result bool
	_ = json.Unmarshal(a[key], &result)
	return result
}

func (a Arguments) Has(key string) bool {
	_, ok := a[key]
	return ok
}

func ErrorResult(message string) string {
	body, err := json.Marshal(map[string]string{"error": message})
	if err != nil {
		return `{"error":"tool operation failed"}`
	}
	return string(body)
}

const MaxToolArguments = 128 << 10

func ParseArguments(fields []Field, raw string) (Arguments, error) {
	a, err := DecodeArguments(raw, MaxToolArguments)
	if err != nil {
		return nil, err
	}
	return ValidateArguments(fields, a)
}

func Specification(name string, fields []Field) llm.Tool {
	properties := map[string]any{}
	needed := []string{}
	for _, f := range fields {
		if f.Schema != nil {
			properties[f.Name] = f.Schema
		} else if item, array := strings.CutSuffix(f.Kind, "_array"); array {
			properties[f.Name] = map[string]any{"type": "array", "items": map[string]string{"type": item}}
		} else {
			properties[f.Name] = map[string]string{"type": f.Kind}
		}
		if f.Required {
			needed = append(needed, f.Name)
		}
	}
	return llm.Tool{Name: name, Parameters: llm.Schema(map[string]any{
		"type": "object", "properties": properties, "required": needed, "additionalProperties": false,
	})}
}
