package common

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// ReadError keeps cancellation semantics when database/sql wins the race to
// roll back an interrupted reader. Do not hide independent database failures.
func ReadError(ctx context.Context, step string, err error) error {
	if err != nil && ctx.Err() != nil {
		var cause *sqlite.Error
		if errors.Is(err, sql.ErrTxDone) || errors.As(err, &cause) && cause.Code()&255 == sqlite3.SQLITE_INTERRUPT {
			return ctx.Err()
		}
	}
	return telemetry.At(step, err)
}
