package progress

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestConcurrentWorkAndNestedScopes(t *testing.T) {
	var workers sync.WaitGroup
	for i := 1; i <= 8; i++ {
		workers.Go(func() {
			var changes int
			tracker := New(Snapshot{}, func(_ Snapshot, change bool) {
				if change {
					changes++
				}
			})
			ctx := With(t.Context(), tracker)
			a := Begin(ctx, Step{Kind: Tool, Tool: "a"})
			b := Begin(ctx, Step{Kind: Tool, Tool: "b"})
			a.End()
			infer := Begin(ctx, Step{Kind: InputReview})
			infer.Provider()
			for range 1000 {
				infer.Data(Thinking, "", i, 0)
			}
			if s := tracker.Snapshot(); s.Current.Thinking != 1000*i || s.Calls != 1 || changes != 5 {
				t.Error(s, changes)
			}
			infer.ProviderDone(100+i, true)
			infer.End()
			if s := tracker.Snapshot(); s.Current.Tool != "b" || s.Tokens != 100+i {
				t.Error(s)
			}
			b.End()
			if s := tracker.Snapshot(); s.Current.Kind != Preparing || s.Current.Tool != "" {
				t.Error(s)
			}
		})
	}
	workers.Wait()
}

func TestCapacityRestoresReview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tracker := New(Snapshot{}, nil)
		ctx, cancel := context.WithTimeout(With(t.Context(), tracker), time.Minute)
		defer cancel()
		review := Begin(ctx, Step{Kind: OutputReview})
		defer review.End()
		slots := make(chan struct{}, 1)
		if !Acquire(ctx, slots, "limit") {
			t.Fatal("immediate admission failed")
		}
		go func() {
			if !Acquire(ctx, slots, "limit") {
				t.Error("slot not acquired")
			}
		}()
		synctest.Wait()
		if v := tracker.Snapshot().Current; v.Kind != Capacity {
			t.Fatal(v)
		}
		time.Sleep(10 * time.Second)
		<-slots
		synctest.Wait()
		s := tracker.Snapshot()
		if s.Current.Kind != OutputReview || s.History[len(s.History)-1].Duration != 10000 {
			t.Fatal(s)
		}
	})
}
