package contract

import (
	context "context"
	json "encoding/json"
	time "time"
)

// Operations defines the domain callbacks needed by persistence.
type Operations struct {
	Evaluate      func(ctx context.Context, program string, definition Definition, call Call, state json.RawMessage, action bool, now time.Time, exec Execution) (Result, error)
	InspectSource func(ctx context.Context, source Source) (Source, Definition, error)
}
