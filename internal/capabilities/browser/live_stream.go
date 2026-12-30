package browser

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxLiveViewers = 4
	maxLiveJPEG    = 2 << 20
)

// LiveSubscription exposes an independent one-frame mailbox per viewer. A
// slow connection skips old frames without slowing the browser or its peers.
type LiveSubscription struct {
	PointerInput bool
	Run          browsercontract.Snapshot
	Frames       <-chan browsercontract.StreamFrame
	stop         func()
	stream       *liveStream
	ownerID      string
}

func (s *LiveSubscription) Close() { s.stop() }

type liveStream struct {
	// The window owns the lifetime, independent of any request or viewer.
	lifetime      context.Context
	now           func() time.Time
	source        browsercontract.LiveFrameSource
	card          *cardPreview
	hasInput      bool
	hasFocusInput bool

	// Serialize size reports without holding the publisher lock during CDP calls.
	resizeMu sync.Mutex
	viewport browsercontract.Viewport
	resizing atomic.Pointer[chan struct{}]

	mu         sync.Mutex
	lastView   time.Time
	closing    bool
	viewers    map[chan browsercontract.StreamFrame]struct{}
	control    chan browsercontract.StreamFrame
	controller browsercontract.Controller
	revision   int64
	stop       context.CancelFunc
	latest     browsercontract.StreamFrame
	seq        uint64
}

func (m *Manager) liveWindow(ctx context.Context, session, id string, mode browsercontract.StreamMode) (browsercontract.Snapshot, *liveStream, error) {
	if mode != browsercontract.StreamObserve && mode != browsercontract.StreamControl {
		return browsercontract.Snapshot{}, nil, browsercontract.ErrInvalid
	}
	run, err := m.store.BrowserRun(ctx, session, id)
	if err != nil {
		return browsercontract.Snapshot{}, nil, err
	}
	snapshot := m.snapshot(run)
	switch snapshot.Status {
	case browsercontract.Ready, browsercontract.Running, browsercontract.WaitingForUser:
	default:
		return browsercontract.Snapshot{}, nil, browsercontract.ErrWindowEnded
	}
	slot := m.lookup(windowKey{session, id})
	if slot == nil {
		return browsercontract.Snapshot{}, nil, browsercontract.ErrWindowEnded
	}
	stream := slot.stream.Load()
	if stream == nil {
		return browsercontract.Snapshot{}, nil, browsercontract.ErrUnavailable
	}
	if mode == browsercontract.StreamControl && (!stream.hasInput || snapshot.Controller != browsercontract.User || snapshot.Status != browsercontract.Ready) {
		return browsercontract.Snapshot{}, nil, browsercontract.ErrControl
	}
	return snapshot, stream, nil
}

func (m *Manager) LiveStreamSnapshot(ctx context.Context, session, id string, mode browsercontract.StreamMode, viewport *browsercontract.Viewport) (browsercontract.Snapshot, error) {
	run, stream, err := m.liveWindow(ctx, session, id, mode)
	if err != nil || viewport == nil {
		return run, err
	}
	size := viewport.Clamped()
	stream.resizeMu.Lock()
	defer stream.resizeMu.Unlock()
	if size == stream.viewport {
		return run, nil
	}
	slot := m.lookup(windowKey{session, id})
	if slot == nil {
		return browsercontract.Snapshot{}, browsercontract.ErrWindowEnded
	}
	// Let the in-flight action finish, including its observation and receipt.
	// Recheck ownership and revision after waiting, before issuing the ticket.
	done := make(chan struct{})
	stream.resizing.Store(&done)
	slot.mu.Lock()
	defer func() {
		slot.mu.Unlock()
		stream.resizing.Store(nil)
		close(done)
	}()
	run, current, err := m.liveWindow(ctx, session, id, mode)
	if err != nil {
		return browsercontract.Snapshot{}, err
	}
	if current != stream || stream.lifetime.Err() != nil {
		return browsercontract.Snapshot{}, browsercontract.ErrWindowEnded
	}
	if engine, ok := slot.engine.(browsercontract.ViewportEngine); ok {
		resizeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if err := engine.ResizeViewport(resizeCtx, size); err != nil {
			// A rejected metrics change does not imply a lost window.
			slog.WarnContext(ctx, "browser resize failed", "window_id", id, "code", browsercontract.ErrorCode(err))
		} else {
			stream.viewport = size
		}
		// A rollback can cause a second reflow. Only fresh frames are safe.
		slot.previews = nil
		stream.refresh()
	}
	return run, nil
}

func (m *Manager) SubscribeFrames(ctx context.Context, session, id string, mode browsercontract.StreamMode, revision int64) (*LiveSubscription, error) {
	run, stream, err := m.liveWindow(ctx, session, id, mode)
	if err != nil {
		return nil, err
	}
	return stream.subscribe(run, mode, revision)
}

func (s *liveStream) subscribe(run browsercontract.Snapshot, mode browsercontract.StreamMode, revision int64) (*LiveSubscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.lifetime.Err() != nil {
		return nil, browsercontract.ErrWindowEnded
	}
	if len(s.viewers) >= maxLiveViewers {
		return nil, browsercontract.ErrCapacity
	}
	frames := make(chan browsercontract.StreamFrame, 1)
	if mode == browsercontract.StreamControl {
		if s.control != nil || s.controller != browsercontract.User {
			return nil, browsercontract.ErrControl
		}
		if revision != s.revision || revision != run.Revision {
			return nil, recorderr.ErrConflict
		}
		s.control = frames
	}
	s.viewers[frames] = struct{}{}
	if s.latest.ID != "" && s.latest.Revision == run.Revision {
		frames <- s.latest
	}
	if s.stop == nil {
		s.startLocked()
	}
	_, pointerInput := s.source.(browsercontract.LivePointerEngine)
	return &LiveSubscription{PointerInput: pointerInput && mode == browsercontract.StreamControl, Run: run, Frames: frames, stream: s, ownerID: recorderr.NewID(), stop: func() { s.unsubscribe(frames) }}, nil
}

func (s *liveStream) startLocked() {
	ctx, cancel := context.WithCancel(s.lifetime)
	s.stop = cancel
	go s.produce(ctx, cancel)
}

func (s *liveStream) unsubscribe(frames chan browsercontract.StreamFrame) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeLocked(frames)
}

func (s *liveStream) removeLocked(frames chan browsercontract.StreamFrame) {
	if _, ok := s.viewers[frames]; !ok {
		return
	}
	if s.control == frames {
		s.control = nil
	}
	delete(s.viewers, frames)
	select {
	case <-frames:
	default:
	}
	close(frames)
	if len(s.viewers) == 0 {
		s.lastView = s.now()
		s.latest = browsercontract.StreamFrame{}
		if s.stop != nil {
			s.stop()
		}
	}
}

func (s *liveStream) produce(ctx context.Context, cancel context.CancelFunc) {
	_ = s.source.StreamFrames(ctx, func(frame browsercontract.LiveFrame) {
		s.publish(ctx, frame)
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	stopped := ctx.Err() != nil
	cancel()
	s.latest = browsercontract.StreamFrame{}
	s.stop = nil
	if stopped && s.lifetime.Err() == nil && len(s.viewers) != 0 {
		// A first viewer can arrive while the source is stopping after the
		// previous last viewer left. Wait for that source to return.
		s.startLocked()
		return
	}
	for frames := range s.viewers {
		s.removeLocked(frames)
	}
}

func (s *liveStream) update(run browsercontract.Run) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if run.Revision != s.revision || run.Controller != s.controller {
		s.refreshLocked()
	}
	s.revision, s.controller = run.Revision, run.Controller
	if s.controller != browsercontract.User {
		s.removeLocked(s.control)
	}
}

func (s *liveStream) refresh() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()
}

func (s *liveStream) refreshLocked() {
	s.latest = browsercontract.StreamFrame{}
	for frames := range s.viewers {
		select {
		case <-frames:
		default:
		}
	}
	if s.stop != nil {
		s.stop()
	}
}

func (s *liveStream) controls(viewer <-chan browsercontract.StreamFrame) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.control != nil && (viewer == nil || viewer == s.control)
}

func (s *liveStream) publish(ctx context.Context, frame browsercontract.LiveFrame) {
	if len(frame.JPEG) == 0 || len(frame.JPEG) > maxLiveJPEG ||
		frame.Width <= 0 || frame.Width > 4096 || frame.Height <= 0 || frame.Height > 4096 {
		return
	}
	size := browsercontract.Viewport{Width: frame.Width, Height: frame.Height}
	if frame.PixelRatio != 0 && (size != size.Clamped() || frame.PixelRatio != size.Scale()) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || len(s.viewers) == 0 {
		return
	}
	s.seq++
	s.latest = browsercontract.StreamFrame{LiveFrame: frame, ID: recorderr.NewID(), Sequence: s.seq, Revision: s.revision}
	if s.card != nil && !frame.LiveOnly {
		scale := max(1, frame.PixelRatio)
		s.card.remember(&cardImage{jpeg: frame.JPEG, width: frame.Width * scale, height: frame.Height * scale})
	}
	for frames := range s.viewers {
		select {
		case <-frames:
		default:
		}
		frames <- s.latest
	}
}
