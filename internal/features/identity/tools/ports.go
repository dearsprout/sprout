package tools

import (
	files "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
)

type Tools struct {
	*assistantdata.Registration
	Store     any
	Workspace files.Service
}
