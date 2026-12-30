package chromium

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"errors"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"time"
)

var _ browsercontract.Engine = (*engine)(nil)

func (e *engine) SetApprovedOrigin(ctx context.Context, origin string) error {
	if origin != "" && permissions.Origin(origin) != origin {
		return browsercontract.ErrInvalid
	}
	release, err := e.enter(ctx)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	old := e.documents.origin
	if origin == "" {
		if old != "" {
			e.network.scope.seal()
			e.forgetObservation()
			if err := e.pageCommand(ctx, "Page.stopLoading", nil, nil); err != nil {
				// Chrome can reject stopLoading after a blocked navigation even while
				// its control pipe remains usable. Verify a blank document instead.
				if _, resetErr := e.discardDocument(ctx); resetErr != nil {
					return errors.Join(err, resetErr)
				}
			}
			if err := e.documents.disable(ctx); err != nil {
				return err
			}
		}
		// An interrupted installation can have scoped the proxy before enabling CDP.
		e.network.scope.setOrigin("")
		return nil
	}
	if origin == old {
		if e.network.scope.hasOrigin(origin) {
			return nil
		}
		return browsercontract.ErrUnavailable
	}
	if old != "" {
		if e.documents.hasNavigationBlock() {
			stopCtx, stopCancel := context.WithTimeout(ctx, 3*time.Second)
			err := e.pageCommand(stopCtx, "Page.stopLoading", nil, nil)
			stopCancel()
			if err != nil {
				return err
			}
		}
		frame, err := e.topFrame(ctx)
		if err != nil {
			return err
		}
		if permissions.Origin(frame.URL) == origin {
			allowed, err := e.documents.allowedNavigation(origin)
			if err != nil {
				return err
			}
			if allowed {
				if err := e.network.scope.adoptOrigin(origin); err != nil {
					return err
				}
				e.documents.setOrigin(origin, frame.ID)
				// Rebinding an already-approved redirect does not replace its
				// document. Keep references returned by that document's observation;
				// a later navigation or control handoff still invalidates them.
				if e.loader != frame.Loader {
					e.forgetObservation()
				}
				return nil
			}
		}
	}
	e.network.scope.seal()
	e.forgetObservation()
	if old != "" {
		// The old page must leave before its requests can use the new scope.
		frame, err := e.discardDocument(ctx)
		if err != nil {
			return err
		}
		if err := e.pageCommand(ctx, "Network.clearBrowserCache", nil, nil); err != nil {
			return err
		}
		e.documents.setOrigin(origin, frame.ID)
		e.network.scope.setOrigin(origin)
		return nil
	}
	frame, err := e.topFrame(ctx)
	if err != nil {
		return err
	}
	if frame.ID == "" || frame.URL == "" {
		return browsercontract.ErrUnavailable
	}
	// A user may have completed verification or filled a form in this document.
	// Re-arm the guard in place after the manager has authorized the live origin;
	// never reload the document merely to return control to the assistant.
	if permissions.Origin(frame.URL) == origin {
		if err := e.documents.enable(ctx, origin, frame.ID); err != nil {
			return err
		}
		e.network.scope.setOrigin(origin)
		return nil
	}
	// Old documents leave while the proxy refuses every destination.
	if frame.URL != "about:blank" {
		frame, err = e.discardDocument(ctx)
		if err != nil {
			return err
		}
	}
	if err := e.pageCommand(ctx, "Network.clearBrowserCache", nil, nil); err != nil {
		return err
	}
	if err := e.documents.enable(ctx, origin, frame.ID); err != nil {
		return err
	}
	e.network.scope.setOrigin(origin)
	return nil
}

func (e *engine) discardDocument(ctx context.Context) (frameInfo, error) {
	var reset struct {
		Loader string `json:"loaderId"`
		Error  string `json:"errorText"`
	}
	if err := e.pageCommand(ctx, "Page.navigate", map[string]string{"url": "about:blank"}, &reset); err != nil {
		return frameInfo{}, err
	}
	if reset.Error != "" {
		return frameInfo{}, browsercontract.ErrUnavailable
	}
	for {
		frame, err := e.topFrame(ctx)
		if err != nil {
			return frameInfo{}, err
		}
		if frame.ID != "" && frame.URL == "about:blank" && (reset.Loader == "" || frame.Loader == reset.Loader) {
			return frame, nil
		}
		if err := pause(ctx, 25*time.Millisecond); err != nil {
			return frameInfo{}, err
		}
	}
}

func (e *engine) checkOrigin(address string) error {
	if address == "chrome-error://chromewebdata/" {
		if e.documents.hasNavigationBlock() {
			return e.documents.navigationError()
		}
		return browsercontract.ErrPageLoad
	}
	if origin := e.documents.origin; origin != "" && permissions.Origin(address) != origin {
		allowed, err := e.documents.allowedNavigation(permissions.Origin(address))
		if err != nil {
			return err
		}
		if !allowed {
			return browsercontract.ErrBlocked
		}
	}
	return nil
}

func (e *engine) guardInput(ctx context.Context, blocked uint64) error {
	if e.documents.origin == "" {
		return nil
	}
	frame, err := e.topFrame(ctx)
	if err != nil {
		return err
	}
	if e.documents.blockedCount.Load() != blocked {
		return e.documents.navigationError()
	}
	if err := e.checkOrigin(frame.URL); err != nil {
		return err
	}
	if frame.Loader != e.loader {
		return browsercontract.ErrStale
	}
	return nil
}
