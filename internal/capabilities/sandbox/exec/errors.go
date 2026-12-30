package exec

import (
	"errors"
)

var ErrOutcomeUnknown = errors.New("process input outcome is unknown; do not replay")
