package chromium

import (
	"context"
	"log/slog"
	"time"

	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

func viewportMetrics(size b.Viewport) map[string]any {
	return map[string]any{
		"width": size.Width, "height": size.Height, "deviceScaleFactor": size.Scale(), "mobile": false,
	}
}

// Each window owns a separate headless display. Isolated subframes and
// screencasts use its native scale, even with a metrics override on the tab.
// The read dimensions are CSS pixels, the update takes physical pixels.
type viewportScreen struct {
	ID      string `json:"id"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Primary bool   `json:"isPrimary"`
}

func (e *engine) primaryScreen(ctx context.Context) (viewportScreen, error) {
	var result struct {
		Screens []viewportScreen `json:"screenInfos"`
	}
	if err := e.pageCommand(ctx, "Emulation.getScreenInfos", nil, &result); err != nil {
		return viewportScreen{}, err
	}
	for _, screen := range result.Screens {
		if screen.Primary && screen.ID != "" && screen.Width > 0 && screen.Height > 0 {
			return screen, nil
		}
	}
	return viewportScreen{}, b.ErrUnavailable
}

func (e *engine) scaleScreen(ctx context.Context, screen viewportScreen, scale int) error {
	return e.pageCommand(ctx, "Emulation.updateScreen", map[string]any{
		"screenId": screen.ID, "width": screen.Width * scale, "height": screen.Height * scale, "devicePixelRatio": scale,
	}, nil)
}

// The action slot owns viewport changes. The reader also needs the new size
// when a popup attaches between commands, so publish it and collect existing
// top-level sessions under the same guard. Never wait for a reply under g.mu.
func (g *documentGuard) setViewport(size b.Viewport) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.viewport = size
	sessions := []string{g.session}
	for _, page := range g.pages {
		if page.session != g.session {
			sessions = append(sessions, page.session)
		}
	}
	return sessions
}

func (e *engine) ResizeViewport(ctx context.Context, size b.Viewport) error {
	if size != size.Clamped() {
		return b.ErrInvalid
	}
	release, err := e.enter(ctx)
	if err != nil {
		return err
	}
	defer release()
	previous := e.documents.viewport
	if size == previous {
		return nil
	}
	var screen viewportScreen
	if previous.Scale() != size.Scale() {
		screen, err = e.primaryScreen(ctx)
		if err != nil {
			return err
		}
	}
	if err := e.releaseMouse(ctx); err != nil {
		return err
	}
	err = e.applyViewport(ctx, size, screen, false)
	if err != nil {
		// Even a timed-out command may have taken effect. Include any tabs
		// attached during the change and restore the active surface first.
		restore, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if restoreErr := e.applyViewport(restore, previous, screen, true); restoreErr != nil {
			slog.WarnContext(ctx, "browser viewport restore failed", "code", b.ErrorCode(restoreErr))
		}
	}
	e.forgetObservation()
	e.refPrefix = ""
	if e.world != 0 {
		// A metrics reply can precede the compositor's first complete frame.
		// A hidden tab or a navigation must not hold the action slot open.
		paint, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		_ = e.waitForPaint(paint)
	}
	return err
}

func (e *engine) applyViewport(ctx context.Context, size b.Viewport, screen viewportScreen, restoring bool) error {
	var failure error
	if screen.ID != "" {
		failure = e.scaleScreen(ctx, screen, size.Scale())
		if failure != nil && !restoring {
			return failure
		}
	}
	for _, session := range e.documents.setViewport(size) {
		if err := e.pipe.call(ctx, "Emulation.setDeviceMetricsOverride", session, viewportMetrics(size), nil); err != nil {
			if !restoring {
				return err
			}
			failure = err
		}
	}
	return failure
}

func (e *engine) scrollStep(ctx context.Context, step b.Step, x, y float64) error {
	size := e.documents.viewport
	dx, dy := 0.0, 0.0
	switch step.Direction {
	case "up":
		dy = -step.Pages * float64(size.Height)
	case "down":
		dy = step.Pages * float64(size.Height)
	case "left":
		dx = -step.Pages * float64(size.Width)
	case "right":
		dx = step.Pages * float64(size.Width)
	}
	return e.pageCommand(ctx, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseWheel", "x": x, "y": y, "deltaX": dx, "deltaY": dy,
	}, nil)
}
