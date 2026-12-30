//go:build !darwin && !linux

package files

import (
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
)

func renameExclusive(from int, source string, to int, destination string) error {
	return workspacefs.ErrUnsupported
}
