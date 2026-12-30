package work

import (
	"database/sql/driver"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	modernsqlite "modernc.org/sqlite"
)

func init() {
	modernsqlite.MustRegisterDeterministicScalarFunction("is_silent_work", 1, func(_ *modernsqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		kind, _ := args[0].(string)
		if workdata.MetadataForWork(kind).BackgroundSilent {
			return int64(1), nil
		}
		return int64(0), nil
	})
}
