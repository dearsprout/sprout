package common

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"math/big"
	modernsqlite "modernc.org/sqlite"
	"strings"
)

func init() {
	// Immutable evidence consists of JSON values, not serialized byte strings.
	// Ignore object key order, whitespace and equivalent numeric spelling while
	// retaining exact arbitrary-precision numbers and SQL NULL vs JSON null.
	modernsqlite.MustRegisterDeterministicScalarFunction("json_equal", 2, func(_ *modernsqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if args[0] == nil || args[1] == nil {
			if args[0] == nil && args[1] == nil {
				return int64(1), nil
			}
			return int64(0), nil
		}
		var values [2]any
		for i, arg := range args {
			var raw string
			switch value := arg.(type) {
			case string:
				raw = value
			case []byte:
				raw = string(value)
			default:
				return nil, fmt.Errorf("JSON equality requires text")
			}
			decoder := json.NewDecoder(strings.NewReader(raw))
			decoder.UseNumber()
			if err := decoder.Decode(&values[i]); err != nil {
				return nil, err
			}
		}
		if sameJSONValue(values[0], values[1]) {
			return int64(1), nil
		}
		return int64(0), nil
	})
}

func sameJSONValue(left, right any) bool {
	switch a := left.(type) {
	case nil:
		return right == nil
	case bool:
		b, ok := right.(bool)
		return ok && a == b
	case string:
		b, ok := right.(string)
		return ok && a == b
	case json.Number:
		b, ok := right.(json.Number)
		if !ok {
			return false
		}
		x, xe := normalizedJSONNumber(string(a))
		y, ye := normalizedJSONNumber(string(b))
		return x == y && xe.Cmp(ye) == 0
	case []any:
		b, ok := right.([]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for i := range a {
			if !sameJSONValue(a[i], b[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		b, ok := right.(map[string]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for key, value := range a {
			other, ok := b[key]
			if !ok || !sameJSONValue(value, other) {
				return false
			}
		}
		return true
	}
	return false
}

// Compare decimal coefficients and exponents without expanding 1e100000000
// into a huge integer. Decoder.UseNumber has already validated JSON syntax.
func normalizedJSONNumber(value string) (string, *big.Int) {
	exponent := new(big.Int)
	if index := strings.IndexAny(value, "eE"); index >= 0 {
		exponent.SetString(value[index+1:], 10)
		value = value[:index]
	}
	sign := ""
	if strings.HasPrefix(value, "-") {
		sign = "-"
		value = value[1:]
	}
	fraction := 0
	if index := strings.IndexByte(value, '.'); index >= 0 {
		fraction = len(value) - index - 1
		value = value[:index] + value[index+1:]
	}
	value = strings.TrimLeft(value, "0")
	if value == "" {
		return "0", new(big.Int)
	}
	coefficient := strings.TrimRight(value, "0")
	exponent.Add(exponent, big.NewInt(int64(len(value)-len(coefficient)-fraction)))
	return sign + coefficient, exponent
}
