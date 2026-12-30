package host

// exitObservation belongs to one launch and is written by its wait closure
// before the manager reads it. It is never inferred from a shell exit code.
type exitObservation struct {
	code   *int
	signal *int
	core   *bool
	err    error
}
