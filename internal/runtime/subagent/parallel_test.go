package subagent

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

func TestTeamBoundsConcurrencyAndJoinsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var live, maxLive, finished atomic.Int32
	started := make(chan struct{}, 3)
	done := make(chan error, 1)
	go func() {
		_, err := Map(ctx, 3, []int{1, 2, 3, 4, 5}, func(ctx context.Context, n int) (int, error) {
			v := live.Add(1)
			defer live.Add(-1)
			defer finished.Add(1)
			for old := maxLive.Load(); v > old && !maxLive.CompareAndSwap(old, v); old = maxLive.Load() {
			}
			started <- struct{}{}
			<-ctx.Done()
			return n, ctx.Err()
		})
		done <- err
	}()
	for range 3 {
		<-started
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if live.Load() != 0 || maxLive.Load() != 3 || finished.Load() != 3 {
		t.Fatal(live.Load(), maxLive.Load(), finished.Load())
	}
}
