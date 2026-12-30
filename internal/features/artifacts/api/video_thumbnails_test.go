package api

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
)

type frameSource struct {
	calls   atomic.Int32
	release chan struct{}
}

func (s *frameSource) VideoThumbnailAt(ctx context.Context, session, id string, seconds float64) ([]byte, error) {
	s.calls.Add(1)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.release:
		return []byte{byte(seconds * 10)}, nil
	}
}

func TestVideoThumbnailCache(t *testing.T) {
	source := &frameSource{release: make(chan struct{})}
	var cache VideoThumbnails
	item := artifactsdata.Artifact{ID: "movie"}
	fetch := func(tenths int) {
		data, err := cache.Get(t.Context(), source, "session", item, tenths)
		if err != nil || data.ETag == "" || len(data.PNG) != 1 || data.PNG[0] != byte(tenths) {
			t.Errorf("thumbnail %d: %v %v", tenths, data, err)
		}
	}
	var group sync.WaitGroup
	for range 10 {
		group.Go(func() { fetch(0) })
	}
	close(source.release)
	group.Wait()
	if source.calls.Load() != 1 {
		t.Fatalf("repeated decodes: %d", source.calls.Load())
	}
	for i := 1; i <= 16; i++ {
		fetch(i)
	}
	fetch(0)
	if source.calls.Load() != 18 || len(cache.frames) != 16 {
		t.Fatal("unbounded cache or no eviction", len(cache.frames), source.calls.Load())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := cache.Get(ctx, source, "session", item, 40); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}
