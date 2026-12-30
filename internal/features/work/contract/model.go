package contract

import (
	"errors"
	"slices"
)

var (
	ErrModelUnavailable = errors.New("model is not configured")

	ErrUnknownModel = errors.New("unknown model")
)

// ModelRequest is the text model policy for new API work. The store resolves it
// only after ruling out a retry and writes the resulting model into the work.
type ModelRequest struct {
	Requested  string
	Candidates []string
}

// CheckRetry allows the originally accepted model even after its removal.
func (r ModelRequest) CheckRetry(accepted string) error {
	if r.Requested != "" && r.Requested != accepted && len(r.Candidates) > 0 && !slices.Contains(r.Candidates, r.Requested) {
		return ErrUnknownModel
	}
	return nil
}

func (r ModelRequest) Resolve() (string, error) {
	if len(r.Candidates) == 0 {
		return "", ErrModelUnavailable
	}
	if r.Requested != "" {
		if !slices.Contains(r.Candidates, r.Requested) {
			return "", ErrUnknownModel
		}
		return r.Requested, nil
	}
	return r.Candidates[0], nil
}
