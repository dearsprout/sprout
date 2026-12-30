package browser

import (
	"context"
	"time"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (m *Manager) Preview(ctx context.Context, session, id, viewer string) (browsercontract.Preview, error) {
	if viewer == "" {
		return m.previewCard(ctx, windowKey{session, id})
	}
	run, slot, err := m.lockWindow(ctx, session, id)
	if err != nil {
		return browsercontract.Preview{}, err
	}
	defer slot.mu.Unlock()
	if slot.device.Load() != nil {
		return browsercontract.Preview{}, browsercontract.ErrDevicePreview
	}
	actionCtx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	engine, ok := slot.engine.(browsercontract.ManualEngine)
	if !ok {
		return browsercontract.Preview{}, browsercontract.ErrInvalid
	}
	if run.Controller != browsercontract.User || run.Status != browsercontract.Ready {
		return browsercontract.Preview{}, browsercontract.ErrControl
	}
	frame, err := engine.CaptureManualFrame(actionCtx)
	if err != nil {
		return browsercontract.Preview{}, m.handleEngineError(ctx, run, slot, err)
	}
	preview := browsercontract.Preview{PNG: frame.PNG, Width: frame.Width, Height: frame.Height}
	if validPreviewSize(frame.PNG) {
		slot.card.remember(&cardImage{png: frame.PNG})
	}
	delete(slot.previews, viewer)
	if frame.Anchor != "" {
		frame.PNG = nil
		preview.FrameID = recorderr.NewID()
		slot.savePreview(viewer, preview.FrameID, run.Revision, frame, time.Now())
	}
	return preview, nil
}

func (slot *window) savePreview(viewer, id string, revision int64, frame browsercontract.ManualFrame, now time.Time) {
	if slot.previews == nil {
		slot.previews = make(map[string]manualPreview)
	}
	var oldestViewer string
	var oldestExpiry time.Time
	for name, previous := range slot.previews {
		if !previous.expiresAt.After(now) {
			delete(slot.previews, name)
		} else if oldestExpiry.IsZero() || previous.expiresAt.Before(oldestExpiry) {
			oldestViewer, oldestExpiry = name, previous.expiresAt
		}
	}
	const maxViewers = 4
	if len(slot.previews) >= maxViewers {
		delete(slot.previews, oldestViewer)
	}
	slot.previews[viewer] = manualPreview{id: id, revision: revision, expiresAt: now.Add(30 * time.Second), frame: frame}
}

func (slot *window) applyManualInput(ctx context.Context, revision int64, action browsercontract.Action) (browsercontract.Page, error) {
	engine, ok := slot.engine.(browsercontract.ManualEngine)
	if !ok {
		return browsercontract.Page{}, browsercontract.ErrInvalid
	}
	for _, preview := range slot.previews {
		if preview.id != action.FrameID || preview.revision != revision || !preview.expiresAt.After(time.Now()) {
			continue
		}
		if *action.X >= preview.frame.Width || *action.Y >= preview.frame.Height {
			return browsercontract.Page{}, browsercontract.ErrInvalid
		}
		slot.previews = nil
		return engine.ApplyManualInput(ctx, preview.frame, browsercontract.ManualInput{
			Kind: action.Kind, X: *action.X, Y: *action.Y, DeltaX: action.DeltaX, DeltaY: action.DeltaY,
		})
	}
	return browsercontract.Page{}, browsercontract.ErrStale
}
