package production

import (
	"context"
	"encoding/json"
)

// Records holds editorial documents and seat references. The RunLog owns the transcript.
type Records interface {
	Load(context.Context, string) (json.RawMessage, error)
	Save(context.Context, string, json.RawMessage) error
}
