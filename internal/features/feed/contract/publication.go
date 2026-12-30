package contract

import (
	"context"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

type PublicationReader interface {
	Revision(context.Context) (int64, error)
	Session(context.Context, string) (string, bool, error)
	Goal(context.Context, string, string) (ReaderContextItem, bool, error)
	Memory() *proactivitydata.UserContext
}

// Publishing verifies the frozen draft and its selected reader context.
const DeskVersion = 4

type FinalEditorialContext struct {
	Version int  `json:"version"`
	Written bool `json:"written"`
	Stories []struct {
		Draft      *Draft `json:"draft"`
		Assignment struct {
			Topic      string   `json:"topic"`
			ContextIDs []string `json:"relevantContextIds"`
		} `json:"assignment"`
	} `json:"stories"`
}

const ReaderTextBytes = 2048
