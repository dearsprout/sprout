package tools

import (
	"errors"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func browserToolError(err error) error {
	if err == nil {
		return nil
	}
	var navigation *browsercontract.NavigationApproval
	if errors.As(err, &navigation) {
		message := rttool.InputError("navigation_requires_authorization: the page attempted to navigate to " + navigation.Origin + "; do not repeat the input or browser.observe. Call browser.act with actions=[{kind:navigate,url:the exact origin}] to authorize and resume the recorded GET navigation (the browser retains the original path privately), or choose another observed source.")
		if errors.Is(err, browsercontract.ErrOutcomeUnknown) {
			return errors.Join(message, err)
		}
		return message
	}
	switch browsercontract.ErrorCode(err) {
	case "condition_not_met":
		return rttool.InputError("condition_not_met: wait ended without the requested visible condition; remaining actions were not dispatched")
	case "page_load_failed":
		return rttool.InputError("page_load_failed: the browser is on a load error page; do not repeat browser.observe. Retry navigation to an observed URL once or report the blockage")
	case "outcome_unknown":
		return errors.Join(rttool.InputError("the browser input may have been applied; inspect the page before retrying"), err)
	case "blocked":
		return rttool.InputError("this browser destination or action is blocked")
	case "covered":
		return rttool.InputError("covered: target is covered; inspect or dismiss the obstruction, do not retry the same ref or bypass it with look")
	case "unsupported":
		return rttool.InputError("unsupported: no input dispatched; use browser.observe with view=text and select a visible element ref")
	case "not_visible", "disabled", "not_editable", "moving", "ambiguous":
		return rttool.InputError(browsercontract.ErrorCode(err) + ": no input dispatched; observe the page and choose a visible, unambiguous supported target")
	case "stale_reference":
		return rttool.InputError("the page changed; call browser.observe for fresh element references")
	case "invalid_action":
		return rttool.InputError("invalid browser action or URL")
	case "busy":
		return rttool.InputError("the browser is busy; inspect its state before retrying")
	case "wrong_controller":
		return rttool.InputError("browser input is paused or controlled by the user; wait for the user to return control")
	case "capacity":
		return rttool.InputError("all browser windows are in use")
	case "interrupted":
		return rttool.InputError("the browser operation was interrupted; observe the page to verify what happened before retrying")
	case "unavailable":
		var startup *browsercontract.StartupError
		if errors.As(err, &startup) {
			return startup
		}
		return rttool.InputError("this browser window is unavailable; check browser.manage_windows")
	case "destination_address_blocked":
		return rttool.InputError("destination_address_blocked: DNS resolved to a non-public or synthetic address; approval succeeded but network isolation refused the destination. Stop retrying other sites and report the network configuration problem")
	case "dns_unavailable":
		return rttool.InputError("dns_unavailable: the configured outbound resolver is unavailable")
	case "proxy_unavailable":
		return rttool.InputError("proxy_unavailable: the configured outbound proxy could not establish the connection")
	case "network_unavailable":
		return rttool.InputError("browser network validation is temporarily unavailable; observe the same window again before continuing")
	case "device_offline":
		return rttool.InputError("发起请求的手机浏览器离线，请在那台手机上把应用切到前台。")
	default:
		return err
	}
}
