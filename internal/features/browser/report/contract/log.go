package contract

import (
	"github.com/dearsprout/sprout/internal/runtime/agent"
)

func FromLog(items []agent.Item) (*Report, error) {
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Role == "user" {
			break
		}
		if len(it.Structured) == 0 {
			continue
		}
		r, e := Parse(string(it.Structured))
		if e != nil {
			return nil, e
		}
		return &r, nil
	}
	return nil, nil
}
