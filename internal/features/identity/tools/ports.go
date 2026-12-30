package tools

import (
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
)

type Tools struct {
	*assistantdata.Registration
	Store any
}
