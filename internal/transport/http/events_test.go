package http

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dearsprout/sprout/internal/shared/record"
)

type eventSignal struct{ record.Signal }

func (s *eventSignal) EventChanges() <-chan struct{} { return s.Watch() }

func TestEventStreamWakeDuringReadPagingAndHeartbeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r := httptest.NewRequestWithContext(ctx, "GET", "/events?afterSeq=9", nil)
		r.Header.Set("Last-Event-ID", "2")
		w := httptest.NewRecorder()
		var signal eventSignal
		core := &httpCore{source: &signal, streams: make(chan struct{}, 1)}
		var calls atomic.Int32
		read := func(_ context.Context, after int64) ([]int64, error) {
			switch calls.Add(1) {
			case 1:
				if after != 2 {
					t.Errorf("cursor=%d", after)
				}
				signal.Notify()
				return nil, nil
			case 2:
				page := make([]int64, eventPageSize)
				for i := range page {
					page[i] = int64(i + 3)
				}
				return page, nil
			case 3:
				return []int64{after, after + 1}, nil
			}
			return nil, nil
		}
		done := make(chan struct{})
		go func() { streamEvents(core, w, r, "change", nil, read, func(id int64) int64 { return id }); close(done) }()
		time.Sleep(eventGap)
		synctest.Wait()
		if calls.Load() != 3 {
			t.Fatalf("missed wake, reads=%d", calls.Load())
		}
		var want strings.Builder
		want.WriteString(": connected\n\n")
		for i := 3; i <= 3+eventPageSize; i++ {
			fmt.Fprintf(&want, "event: change\nid: %d\ndata: %d\n\n", i, i)
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if calls.Load() != 3 {
			t.Fatalf("idle reads=%d", calls.Load())
		}
		time.Sleep(12 * time.Second)
		synctest.Wait()
		if calls.Load() != 7 {
			t.Fatal("fallback or heartbeat missing", calls.Load())
		}
		cancel()
		<-done
		if w.Body.String() != want.String()+": keepalive\n\n" {
			t.Fatal("replay, order or heartbeat mismatch")
		}
		if len(core.streams) != 0 {
			t.Fatal("leaked stream slot")
		}
	})
}

func TestIdleStatusRefreshKeepsSubscriberDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var signal eventSignal
		a := &activityRoutes{httpCore: &httpCore{source: &signal}, store: &assistantStatusStub{}}
		first, closeFirst := a.subscribeAssistantStatus("session-2")
		defer closeFirst()
		start := (<-first).snapshot.ObservedAt
		time.Sleep(3 * time.Second)
		second, closeSecond := a.subscribeAssistantStatus("session-2")
		defer closeSecond()
		joined := (<-second).snapshot.ObservedAt
		<-first
		time.Sleep(6 * time.Second)
		signal.Notify()
		<-first
		<-second
		if got := (<-first).snapshot.ObservedAt.Sub(start); got != assistantStatusRefresh {
			t.Fatalf("first subscriber refresh after %v", got)
		}
		<-second
		if got := (<-second).snapshot.ObservedAt.Sub(joined); got != assistantStatusRefresh {
			t.Fatalf("second subscriber refresh after %v", got)
		}
	})
}
