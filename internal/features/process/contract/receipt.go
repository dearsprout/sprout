package contract

import (
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

// Stop retains exact action ownership and whether its terminal result still
// needs a durable receipt before the host can be acknowledged.
type Stop struct {
	Owner          hostport.Owner
	AwaitingResult bool
}
