package common

import (
	"database/sql/driver"
	"fmt"
	modernsqlite "modernc.org/sqlite"
	"regexp"
	"time"
)

func init() {
	// REGEXP is SQLite's standard application-defined regular expression hook.
	// Schema checks use it to retain ID/hash validation at the storage boundary.
	modernsqlite.MustRegisterDeterministicScalarFunction("regexp", 2, func(_ *modernsqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if args[0] == nil || args[1] == nil {
			return nil, nil
		}
		pattern, ok := args[0].(string)
		if !ok {
			return nil, fmt.Errorf("regexp pattern is not text")
		}
		value, ok := args[1].(string)
		if !ok {
			return nil, fmt.Errorf("regexp value is not text")
		}
		matched, err := regexp.MatchString(pattern, value)
		if err != nil {
			return nil, err
		}
		if matched {
			return int64(1), nil
		}
		return int64(0), nil
	})
}

// Time reads timestamp expressions as well as declared DATETIME columns.
// SQLite expressions lose the declared type metadata used by database/sql.
type Time struct {
	time.Time
	Valid bool
}

func (t *Time) Scan(value any) error {
	if value == nil {
		t.Time = time.Time{}
		t.Valid = false
		return nil
	}
	if v, ok := value.(time.Time); ok {
		t.Time = v.UTC()
		t.Valid = true
		return nil
	}
	var text string
	switch v := value.(type) {
	case string:
		text = v
	case []byte:
		text = string(v)
	default:
		return fmt.Errorf("invalid SQLite timestamp type %T", value)
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05.999999999", "2006-01-02"} {
		v, err := time.Parse(layout, text)
		if err == nil {
			t.Time = v.UTC()
			t.Valid = true
			return nil
		}
	}
	return fmt.Errorf("invalid SQLite timestamp %q", text)
}
