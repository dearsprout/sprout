package contract

import (
	"context"
	"errors"

	network "github.com/dearsprout/sprout/internal/shared/network"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

var (
	ErrPageLoad      = errors.New("browser document failed to load")
	ErrDeviceOffline = errors.New("the selected browser device is offline")
	ErrDevicePreview = errors.New("this device window has no remote preview")
)

// StartupError keeps host-specific repair instructions out of ordinary error
// formatting. Only setup status and local tool results may include Repair.
type StartupError struct {
	Reason string
	Repair string `json:"-"`
}

func (e *StartupError) Error() string { return e.Reason }
func (e *StartupError) Unwrap() error { return ErrUnavailable }

func StartupMessage(err error) string {
	var startup *StartupError
	if errors.As(err, &startup) {
		return startup.Reason + startup.Repair
	}
	return ""
}

const NotEnabledMessage = `还没启用浏览器。可用 setup.install(item="browser") 启用。`

// A manager can reject a new window before the launcher is called.
func UnavailableError(source any) *StartupError {
	if p, ok := source.(interface{ UnavailableError() *StartupError }); ok {
		return p.UnavailableError()
	}
	return &StartupError{Reason: NotEnabledMessage}
}

// NavigationApproval identifies an observed top-level redirect requiring its
// own site authorization. Only the origin is exposed, never URL credentials,
// query tokens or a potentially sensitive path.
type NavigationApproval struct{ Origin string }

func (e *NavigationApproval) Error() string {
	return "top-level navigation requires website authorization"
}
func (e *NavigationApproval) Unwrap() error { return ErrBlocked }

func ErrorCode(err error) string {
	if errors.Is(err, ErrOutcomeUnknown) {
		return "outcome_unknown"
	}
	var navigation *NavigationApproval
	if errors.As(err, &navigation) {
		return "navigation_requires_authorization"
	}
	switch {
	case errors.Is(err, ErrConditionNotMet):
		return "condition_not_met"
	case errors.Is(err, ErrCovered):
		return "covered"
	case errors.Is(err, ErrNotVisible):
		return "not_visible"
	case errors.Is(err, ErrDisabled):
		return "disabled"
	case errors.Is(err, ErrNotEditable):
		return "not_editable"
	case errors.Is(err, ErrMoving):
		return "moving"
	case errors.Is(err, ErrAmbiguous):
		return "ambiguous"
	case errors.Is(err, ErrUnsupported):
		return "unsupported"
	case errors.Is(err, ErrPageLoad):
		return "page_load_failed"
	case errors.Is(err, network.ErrAddressBlocked):
		return "destination_address_blocked"
	case errors.Is(err, network.ErrDNS):
		return "dns_unavailable"
	case errors.Is(err, network.ErrProxy):
		return "proxy_unavailable"

	case errors.Is(err, ErrOutcomeUnknown):
		return "outcome_unknown"
	case errors.Is(err, ErrDuplicateInput):
		return "duplicate_input"
	case errors.Is(err, ErrBlocked):
		return "blocked"
	case errors.Is(err, ErrStale):
		return "stale_reference"
	case errors.Is(err, ErrStaleFocus):
		return "stale_focus"
	case errors.Is(err, ErrInvalid), errors.Is(err, recorderr.ErrInvalid):
		return "invalid_action"
	case errors.Is(err, ErrBusy):
		return "busy"
	case errors.Is(err, ErrControl):
		return "wrong_controller"
	case errors.Is(err, ErrCapacity):
		return "capacity"
	case errors.Is(err, ErrHistory):
		return "history_unavailable"
	case errors.Is(err, ErrWindowEnded):
		return "window_ended"
	case errors.Is(err, ErrNetworkUnavailable):
		return "network_unavailable"
	case errors.Is(err, ErrPreviewUnavailable):
		return "preview_unavailable"
	case errors.Is(err, ErrUnavailable):
		return "unavailable"
	case errors.Is(err, ErrDeviceOffline):
		return "device_offline"
	case errors.Is(err, ErrDevicePreview):
		return "device_preview_unavailable"
	case errors.Is(err, recorderr.ErrConflict):
		return "revision_conflict"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "interrupted"
	default:
		return "action_failed"
	}
}
