package contract

import (
	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// Source availability is checked before a tool call has a run context.
func SearchAvailable(s webcap.Searcher, w workdata.Work) bool {
	if live, ok := s.(interface{ AvailableForWork(workdata.Work) bool }); ok {
		return live.AvailableForWork(w)
	}
	return webcap.Available(s, "")
}
