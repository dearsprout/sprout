package subagent

import (
	"context"
	"errors"
	"sync"
)

// Map joins every child before returning, preserves input order and cancels
// siblings on infrastructure failure. Products can return domain failures as
// values when other agents should continue. No child occupies a queue worker
// while its parent is waiting, so bounded worker pools cannot deadlock.
func Map[I, O any](ctx context.Context, limit int, inputs []I, run func(context.Context, I) (O, error)) ([]O, error) {
	if limit < 1 || run == nil {
		return nil, errors.New("invalid agent team")
	}
	child, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	out := make([]O, len(inputs))
	var wg sync.WaitGroup
	indices := make(chan int)
	for range min(limit, len(inputs)) {
		wg.Go(func() {
			for i := range indices {
				if child.Err() != nil {
					return
				}
				v, err := run(child, inputs[i])
				if err != nil {
					cancel(err)
					return
				}
				out[i] = v
			}
		})
	}
dispatch:
	for i := range inputs {
		select {
		case <-child.Done():
			break dispatch
		case indices <- i:
		}
	}
	close(indices)
	wg.Wait()
	if err := context.Cause(child); err != nil {
		return nil, err
	}
	return out, nil
}
