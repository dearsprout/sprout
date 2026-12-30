package browser

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"errors"
	"github.com/dearsprout/sprout/internal/shared/network"
)

// All origin transitions are serialized on the window lock.
func (w *window) setApprovedOrigin(ctx context.Context, origin string) error {
	if origin == "" && w.approvedOrigin == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	if err := w.engine.SetApprovedOrigin(ctx, origin); err != nil {
		// A lost protocol reply can leave the guard in an unknown state.
		return errors.Join(browsercontract.ErrUnavailable, err)
	}
	return nil
}

func (w *window) currentApprovedURL(ctx context.Context, origin string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	address, err := w.engine.CurrentURL(ctx)
	if err != nil {
		return "", err
	}
	if address == "" {
		return "", browsercontract.ErrUnavailable
	}
	if network.Origin(address) != origin {
		return "", browsercontract.ErrBlocked
	}
	return address, nil
}

func (w *window) prepareOrigin(ctx context.Context, operator browsercontract.Controller, action browsercontract.Action) error {
	if action.Step != nil {
		if action.Step.Kind == "navigate" {
			action.Kind = "navigate"
			action.URL = action.Step.URL
		} else {
			action.Kind = "observe"
		}
	}
	if operator == browsercontract.User {
		return w.setApprovedOrigin(ctx, "")
	}
	if action.Kind == "tab_new" || action.Kind == "tab_switch" {
		return nil
	}
	origin := w.approvedOrigin
	switch action.Kind {
	case "navigate":
		if action.ApprovedOrigin != "" {
			origin = action.ApprovedOrigin
		}
		if origin != "" && network.Origin(action.URL) != origin {
			return browsercontract.ErrBlocked
		}
	case "observe", "click", "type":
		if action.ApprovedOrigin != "" {
			if origin != "" && origin != action.ApprovedOrigin {
				return browsercontract.ErrStale
			}
			origin = action.ApprovedOrigin
		}
	}
	if origin == "" {
		return nil
	}
	if err := w.setApprovedOrigin(ctx, origin); err != nil {
		return err
	}
	w.approvedOrigin = origin
	if action.Kind != "navigate" {
		_, err := w.currentApprovedURL(ctx, origin)
		return err
	}
	return nil
}

func checkApprovedPage(page browsercontract.Page, origin string) error {
	if origin != "" && network.Origin(page.URL) != origin {
		return browsercontract.ErrBlocked
	}
	return nil
}
