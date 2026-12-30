package common

import (
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"time"
)

// collectRows drains and closes a SQL result, propagating both scan and cursor errors.
func CollectRows[T any](rows *sql.Rows, scan func(Scanner) (T, error)) ([]T, error) {
	defer rows.Close()
	result := []T{}
	for rows.Next() {
		value, err := scan(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

func AppendRows[T any](values []T, rows *sql.Rows, scan func(Scanner) (T, error)) ([]T, error) {
	added, err := CollectRows(rows, scan)
	if err != nil {
		return nil, err
	}
	return append(values, added...), nil
}

func ScanScalar[T any](row Scanner) (T, error) {
	var value T
	err := row.Scan(&value)
	return value, err
}

func Affected(result sql.Result) int64 {
	if result == nil {
		return 0
	}
	count, _ := result.RowsAffected()
	return count
}

// jsonArray binds a typed slice as the single JSON value used by json_each.
func JsonArray[T any](value []T) string {
	if value == nil {
		return "[]"
	}
	if dates, ok := any(value).([]time.Time); ok {
		canonical := make([]string, len(dates))
		for i, v := range dates {
			canonical[i] = v.UTC().Format(databaseTimeLayout)
		}
		encoded, _ := json.Marshal(canonical)
		return string(encoded)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		panic("encode SQL array: " + err.Error())
	}
	return string(encoded)
}

// jsonDestination decodes structured JSON columns without driver-specific mapping.
type jsonDestination struct{ value any }

func JsonInto(value any) sql.Scanner { return jsonDestination{value} }

func (d jsonDestination) Scan(value any) error {
	if scanner, ok := d.value.(sql.Scanner); ok {
		return scanner.Scan(value)
	}
	switch v := value.(type) {
	case nil:
		return nil
	case string:
		return json.Unmarshal([]byte(v), d.value)
	case []byte:
		return json.Unmarshal(v, d.value)
	default:
		return fmt.Errorf("invalid JSON column type %T", value)
	}
}

type timeDestination struct {
	required *time.Time
	nullable **time.Time
}

func TimeInto(value *time.Time) sql.Scanner { return timeDestination{required: value} }

func NullableTimeInto(value **time.Time) sql.Scanner { return timeDestination{nullable: value} }

func (d timeDestination) Scan(value any) error {
	var decoded Time
	if err := decoded.Scan(value); err != nil {
		return err
	}
	if d.nullable != nil {
		if !decoded.Valid {
			*d.nullable = nil
		} else {
			v := decoded.Time
			*d.nullable = &v
		}
	} else {
		*d.required = decoded.Time
	}
	return nil
}

type jsonParameter struct{ value any }

func JsonBind(value any) driver.Valuer { return jsonParameter{value} }

func (p jsonParameter) Value() (driver.Value, error) {
	v := reflect.ValueOf(p.value)
	if !v.IsValid() {
		return nil, nil
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice:
		if v.IsNil() {
			return nil, nil
		}
	}

	raw, err := json.Marshal(p.value)
	if err != nil {
		return nil, err
	}
	return string(raw), nil
}

const databaseTimeLayout = "2006-01-02 15:04:05.000000000+00:00"

type timeParameter struct{ value any }

func TimeBind(value any) driver.Valuer { return timeParameter{value} }

func (p timeParameter) Value() (driver.Value, error) {
	switch v := p.value.(type) {
	case time.Time:
		return v.UTC().Format(databaseTimeLayout), nil
	case *time.Time:
		if v == nil {
			return nil, nil
		}
		return v.UTC().Format(databaseTimeLayout), nil
	default:
		return nil, fmt.Errorf("invalid database time type %T", p.value)
	}
}

func SHA256Hex(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

// SHA256Bind preserves SQL NULL for optional file references. The column
// constraint rejects any non-NULL digest with an incorrect length.
func SHA256Bind(sum []byte) any {
	if sum == nil {
		return nil
	}
	return hex.EncodeToString(sum)
}
