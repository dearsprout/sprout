package record

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConcurrentBroadcastDuringRead(t *testing.T) {
	var signal Signal
	var revision atomic.Int64
	const writes = 1000
	var readers sync.WaitGroup
	var ready sync.WaitGroup
	for range 32 {
		ready.Add(1)
		readers.Go(func() {
			deadline := time.NewTimer(5 * time.Second)
			defer deadline.Stop()
			for first := true; ; first = false {
				ch := signal.Watch()
				if first {
					ready.Done()
				}
				if revision.Load() == writes {
					return
				}
				select {
				case <-ch:
				case <-deadline.C:
					t.Error("missed final change")
					return
				}
			}
		})
	}
	ready.Wait()
	var writers sync.WaitGroup
	for range 4 {
		writers.Go(func() {
			for range writes / 4 {
				revision.Add(1)
				signal.Notify()
			}
		})
	}
	writers.Wait()
	readers.Wait()
	select {
	case <-signal.Watch():
		t.Fatal("stale notification")
	default:
	}
}
