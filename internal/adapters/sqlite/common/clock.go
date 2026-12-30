package common

import (
	"database/sql/driver"
	modernsqlite "modernc.org/sqlite"
	"time"
)

func init() {
	// SQLite's built-in wall clock is millisecond-precision. Status observations
	// must not precede a checkpoint written in the same millisecond by Go.
	// This nondeterministic application clock is used once per statement through
	// a materialized CTE, never as a SQL dialect translation or mutable global.
	modernsqlite.MustRegisterScalarFunction("utc_now", 0, func(_ *modernsqlite.FunctionContext, _ []driver.Value) (driver.Value, error) {
		return time.Now().UTC().Format(databaseTimeLayout), nil
	})
}
