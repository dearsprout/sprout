package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/jpeg"
	"image/png"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"github.com/dearsprout/sprout/internal/shared/network"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const (
	cardCaptureTimeout = 2 * time.Second
	cardSaveInterval   = 5 * time.Second
)

// A card has no input anchor. Keep one immutable image across viewer
// disconnects, independent of the window lock and interactive frame IDs.
type cardPreview struct {
	latest  atomic.Pointer[cardImage]
	changed chan struct{}
	saveMu  sync.Mutex // order in-flight writes before the terminal snapshot
}

type cardImage struct {
	jpeg          []byte
	width, height int
	once          sync.Once
	png           []byte
}

func validPreviewSize(body []byte) bool {
	if len(body) <= browsercontract.StandardSnapshotBytes {
		return len(body) > 0
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(body))
	return err == nil && len(body) <= browsercontract.SnapshotByteLimit(cfg.Width, cfg.Height)
}

// The CDP reader only publishes a pointer. Conversion and storage happen
// on demand or in the existing lifetime watcher.
func (c *cardPreview) remember(image *cardImage) {
	c.latest.Store(image)
	select {
	case c.changed <- struct{}{}:
	default:
	}
}

func (f *cardImage) image() []byte {
	if f == nil {
		return nil
	}
	f.once.Do(func() {
		if len(f.jpeg) == 0 {
			return
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(f.jpeg))
		if err != nil || cfg.Width != f.width || cfg.Height != f.height {
			return
		}
		img, err := jpeg.Decode(bytes.NewReader(f.jpeg))
		if err != nil {
			return
		}
		var body bytes.Buffer
		encoder := png.Encoder{CompressionLevel: png.BestSpeed}
		if encoder.Encode(&body, img) == nil && body.Len() <= browsercontract.SnapshotByteLimit(cfg.Width, cfg.Height) {
			f.png = body.Bytes()
		}
	})
	return f.png
}

func (m *Manager) previewCard(ctx context.Context, key windowKey) (browsercontract.Preview, error) {
	captureCtx, cancel := context.WithTimeout(ctx, cardCaptureTimeout)
	defer cancel()
	run, slot, err := m.lockWindow(captureCtx, key.session, key.id)
	if errors.Is(err, browsercontract.ErrBusy) || errors.Is(err, browsercontract.ErrUnavailable) {
		// TryLock can fail before the store has verified session ownership.
		run, err = m.store.BrowserRun(captureCtx, key.session, key.id)
		if err != nil {
			return browsercontract.Preview{}, err
		}
		if run.Runtime == "device" {
			return browsercontract.Preview{}, browsercontract.ErrDevicePreview
		}
		return m.lastPreview(ctx, key, m.lookup(key), run)
	}
	if err != nil {
		return browsercontract.Preview{}, err
	}
	if run.Runtime == "device" || slot.device.Load() != nil {
		slot.mu.Unlock()
		return browsercontract.Preview{}, browsercontract.ErrDevicePreview
	}
	if stream := slot.stream.Load(); stream != nil {
		stream.mu.Lock()
		live := stream.latest.ID != "" && !stream.latest.LiveOnly && stream.latest.Revision == run.Revision
		stream.mu.Unlock()
		if live {
			slot.mu.Unlock()
			return m.lastPreview(ctx, key, slot, run)
		}
	}
	err = slot.captureCard(captureCtx)
	if ctx.Err() != nil {
		return browsercontract.Preview{}, ctx.Err()
	}
	// Never hide a rejected destination or an explicit access denial.
	if errors.Is(err, browsercontract.ErrBlocked) || errors.Is(err, network.ErrAddressBlocked) ||
		errors.Is(err, browsercontract.ErrControl) || errors.Is(err, browsercontract.ErrNetworkUnavailable) ||
		errors.Is(err, network.ErrDNS) || errors.Is(err, network.ErrProxy) {
		return browsercontract.Preview{}, err
	}
	return m.lastPreview(ctx, key, slot, run)
}

// Transfer the window lock to the single capture. The HTTP request has a
// hard deadline even if a CDP guard is still releasing its own lock. Further
// cards take the busy path and cannot queue more captures behind this one.
func (slot *window) captureCard(ctx context.Context) error {
	done := make(chan error, 1)
	go func() {
		body, err := slot.engine.Screenshot(ctx)
		if err == nil && ctx.Err() == nil && validPreviewSize(body) {
			slot.card.remember(&cardImage{png: body})
		}
		slot.mu.Unlock()
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Manager) lastPreview(ctx context.Context, key windowKey, slot *window, run browsercontract.Run) (browsercontract.Preview, error) {
	if slot != nil {
		if slot.device.Load() != nil {
			return browsercontract.Preview{}, browsercontract.ErrDevicePreview
		}
		if latest := slot.card.latest.Load(); latest != nil && run.CreatedAt.Equal(slot.createdAt) {
			if body := latest.image(); len(body) != 0 {
				return browsercontract.Preview{PNG: body}, nil
			}
		}
	}
	if m.snapshots != nil {
		readCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		snapshot, err := m.snapshots.BrowserSnapshot(readCtx, key.session, key.id)
		if err == nil && len(snapshot.PNG) > 0 {
			return browsercontract.Preview{PNG: snapshot.PNG}, nil
		}
		if err != nil && !errors.Is(err, recorderr.ErrNotFound) && !errors.Is(err, context.DeadlineExceeded) {
			return browsercontract.Preview{}, err
		}
	}
	return browsercontract.Preview{}, browsercontract.ErrPreviewUnavailable
}

func (slot *window) cachedTabs() json.RawMessage {
	if tabs := slot.tabs.Load(); tabs != nil && *tabs != nil {
		if data, err := json.Marshal(*tabs); err == nil {
			return data
		}
	}
	return json.RawMessage("[]")
}

func (m *Manager) saveCard(ctx context.Context, key windowKey, slot *window) {
	image := slot.card.latest.Load().image()
	if len(image) == 0 {
		return
	}
	slot.card.saveMu.Lock()
	defer slot.card.saveMu.Unlock()
	if slot.terminal.Load() != nil || ctx.Err() != nil {
		return
	}
	saveCtx, cancel := context.WithTimeout(ctx, snapshotTimeout)
	defer cancel()
	if err := m.snapshots.SaveBrowserSnapshot(saveCtx, key.session, key.id, image, slot.cachedTabs()); err != nil {
		slog.WarnContext(ctx, "browser preview save failed", "window_id", key.id, "code", browsercontract.ErrorCode(err))
	}
}
