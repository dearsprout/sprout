package contract

import (
	_ "embed"
	"encoding/json"
)

type Result struct {
	Data               json.RawMessage
	State              json.RawMessage
	InvalidatedQueries []string
	Task               *TaskRequest
}
