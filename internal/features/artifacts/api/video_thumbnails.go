package api

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sync"
	"time"

	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
)

type FrameReader interface {
	VideoThumbnailAt(context.Context, string, string, float64) ([]byte, error)
}

type frameKey struct {
	session, id string
	modified    time.Time
	tenths      int
}

type Frame struct {
	PNG  []byte
	ETag string
}

type frameResult struct {
	done  chan struct{}
	frame Frame
	err   error
}

// VideoThumbnails is instance-local. The caller must recheck the live artifact
// before every lookup. Coalesce simultaneous requests from visible cards.
type VideoThumbnails struct {
	mu     sync.Mutex
	frames map[frameKey]*frameResult
	order  []frameKey
	slots  chan struct{}
}

func (c *VideoThumbnails) Get(ctx context.Context, store FrameReader, session string, item artifactsdata.Artifact, tenths int) (Frame, error) {
	if err := ctx.Err(); err != nil {
		return Frame{}, err
	}
	key := frameKey{session, item.ID, item.ModifiedAt, tenths}
	c.mu.Lock()
	if c.frames == nil {
		c.frames = make(map[frameKey]*frameResult)
		c.slots = make(chan struct{}, 2)
	}
	hit := c.frames[key]
	c.mu.Unlock()
	if hit != nil {
		return hit.wait(ctx)
	}
	// Limit full-video reads before loading the blob, as well as native work.
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	select {
	case c.slots <- struct{}{}:
	case <-ctx.Done():
		return Frame{}, ctx.Err()
	}
	defer func() { <-c.slots }()
	c.mu.Lock()
	if hit := c.frames[key]; hit != nil {
		c.mu.Unlock()
		return hit.wait(ctx)
	}
	entry := &frameResult{done: make(chan struct{})}
	c.frames[key] = entry
	c.mu.Unlock()

	entry.frame.PNG, entry.err = store.VideoThumbnailAt(ctx, session, item.ID, float64(tenths)/10)
	if entry.err == nil && len(entry.frame.PNG) > 0 && len(entry.frame.PNG) <= media.MaxThumbnailBytes {
		entry.frame.ETag = fmt.Sprintf(`"%x"`, sha256.Sum256(entry.frame.PNG))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry.frame.ETag == "" {
		entry.frame.PNG = nil
		delete(c.frames, key)
	} else {
		const maxEntries = 16
		if len(c.order) == maxEntries {
			delete(c.frames, c.order[0])
			c.order = c.order[1:]
		}
		c.order = append(c.order, key)
	}
	close(entry.done)
	return entry.frame, entry.err
}

func (f *frameResult) wait(ctx context.Context) (Frame, error) {
	select {
	case <-ctx.Done():
		return Frame{}, ctx.Err()
	case <-f.done:
		return f.frame, f.err
	}
}
