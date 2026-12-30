package chromium

import (
	"context"
	"errors"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

var errProxyQueueFull = errors.New("browser network wait queue is full")

// CONNECT occupies a slot for the full tunnel lifetime. Keep separate bounds
// for live connections and queued handlers; cancellation never replays a request.
type proxyAdmission struct {
	active   chan struct{}
	admitted chan struct{}
}

func newProxyAdmission(active, queued int) *proxyAdmission {
	return &proxyAdmission{active: make(chan struct{}, active), admitted: make(chan struct{}, active+queued)}
}

func (a *proxyAdmission) acquire(ctx context.Context, revoked <-chan struct{}) (func(), error) {
	select {
	case a.admitted <- struct{}{}:
	default:
		return nil, errProxyQueueFull
	}
	select {
	case a.active <- struct{}{}:
		// Cancellation and an available slot can become ready together. A request
		// queued under an old scope must not enter the next document's scope.
		var err error
		select {
		case <-revoked:
			err = contract.ErrBlocked
		default:
			err = ctx.Err()
		}
		if err != nil {
			<-a.active
			<-a.admitted
			return nil, err
		}
		return func() { <-a.active; <-a.admitted }, nil
	case <-ctx.Done():
		<-a.admitted
		return nil, ctx.Err()
	case <-revoked:
		<-a.admitted
		return nil, contract.ErrBlocked
	}
}
