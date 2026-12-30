package chromium

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var _ browsercontract.LiveInputEngine = (*engine)(nil)

type liveDocumentWorld struct {
	frame  string
	loader string
	id     int
}

var liveKeys = map[string]int{
	"Backspace": 8, "Tab": 9, "Enter": 13, "Escape": 27,
	"PageUp": 33, "PageDown": 34, "End": 35, "Home": 36,
	"ArrowLeft": 37, "ArrowUp": 38, "ArrowRight": 39, "ArrowDown": 40, "Delete": 46,
}

func validLiveInput(frame browsercontract.LiveFrame, input browsercontract.LiveInput) bool {
	if frame.Width < 1 || frame.Height < 1 {
		return false
	}
	inside := func(x, y int) bool { return x >= 0 && x < frame.Width && y >= 0 && y < frame.Height }
	end := input.ToX != 0 || input.ToY != 0
	coordinates := input.X != 0 || input.Y != 0 || end
	delta := input.DeltaX != 0 || input.DeltaY != 0
	plain := input.Text == "" && input.Key == ""
	switch input.Kind {
	case "pointer_click", "pointer_down", "pointer_move", "pointer_up":
		return plain && !end && !delta && inside(input.X, input.Y)
	case "pointer_drag":
		return plain && !delta && inside(input.X, input.Y) && inside(input.ToX, input.ToY) &&
			(input.X != input.ToX || input.Y != input.ToY)
	case "scroll":
		return plain && !end && delta && inside(input.X, input.Y) &&
			input.DeltaX >= -maxScrollDelta && input.DeltaX <= maxScrollDelta &&
			input.DeltaY >= -maxScrollDelta && input.DeltaY <= maxScrollDelta
	case "insert_text", "clipboard_paste":
		return !coordinates && !delta && input.Key == "" && input.Text != "" && validLiveText(input.Text)
	case "key":
		return !coordinates && !delta && input.Text == "" && liveKeys[input.Key] != 0
	case "clipboard_copy":
		return plain && !coordinates && !delta
	default:
		return false
	}
}

func validLiveText(text string) bool {
	return len(text) <= maxInputBytes && utf8.ValidString(text) && !strings.ContainsRune(text, '\x00')
}

func (e *engine) ApplyLiveInput(ctx context.Context, frame browsercontract.LiveFrame, input browsercontract.LiveInput) (browsercontract.LiveInputResult, error) {
	if !validLiveInput(frame, input) {
		return browsercontract.LiveInputResult{}, browsercontract.ErrInvalid
	}
	release, err := e.enter(ctx)
	if err != nil {
		return browsercontract.LiveInputResult{}, err
	}
	defer release()
	if input.Kind == "pointer_move" || input.Kind == "pointer_up" {
		return e.continueLivePointer(ctx, frame, input)
	}
	if e.livePointer.owner != "" {
		return browsercontract.LiveInputResult{}, browsercontract.ErrBusy
	}
	anchor, err := e.validateLiveFrame(ctx, frame)
	if err != nil {
		return browsercontract.LiveInputResult{}, err
	}
	inside := func(x, y int) bool {
		return float64(x) < anchor.Viewport.ClientWidth && float64(y) < anchor.Viewport.ClientHeight
	}
	switch input.Kind {
	case "pointer_click", "pointer_down", "scroll", "pointer_drag":
		if !inside(input.X, input.Y) || input.Kind == "pointer_drag" && !inside(input.ToX, input.ToY) {
			return browsercontract.LiveInputResult{}, browsercontract.ErrInvalid
		}
	}
	if err := e.network.validateURL(ctx, anchor.Frame.URL); err != nil {
		return browsercontract.LiveInputResult{}, err
	}
	if input.Kind == "clipboard_copy" {
		result, err := e.copyLiveSelection(ctx, anchor.Frame, frame)
		if err == nil && input.FocusedInput {
			result.Focus, _ = e.focusAfterInput(ctx, anchor.Frame, "", input)
		}
		return result, err
	}
	boundEdit := input.FocusedInput && editsFocusedField(input)
	var nextFocus string
	if input.FocusedInput {
		nextFocus, err = e.prepareFocusedInput(ctx, anchor.Frame, input)
		if err != nil {
			return browsercontract.LiveInputResult{}, err
		}
	}
	if !boundEdit {
		if err := e.preflightLiveInput(ctx, anchor.Frame, input); err != nil {
			return browsercontract.LiveInputResult{}, err
		}
	}
	if _, err := e.validateLiveFrame(ctx, frame); err != nil {
		return browsercontract.LiveInputResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return browsercontract.LiveInputResult{}, err
	}

	// Input can leave every pixel unchanged. Drop semantic references without
	// making the viewer wait for another frame in that case.
	e.refs = nil
	if input.Kind == "pointer_down" {
		return e.beginLivePointer(ctx, frame, anchor, input)
	}
	blocked := e.documents.blockedCount.Load()
	var before map[string]bool
	if input.Kind == "key" {
		before = e.documents.tabIDs()
	}
	if boundEdit {
		if err := e.dispatchFocusedInput(ctx, anchor.Frame, input); err != nil {
			return browsercontract.LiveInputResult{}, err
		}
	} else if err := e.dispatchLiveInput(ctx, input); err != nil {
		return browsercontract.LiveInputResult{}, errors.Join(browsercontract.ErrOutcomeUnknown, err)
	}
	if before != nil {
		if err := e.waitForInputEffects(ctx, before); err != nil {
			return browsercontract.LiveInputResult{}, errors.Join(browsercontract.ErrOutcomeUnknown, err)
		}
	}
	// Live input only returns location metadata, even after a navigation.
	page, err := e.readAfterInput(ctx, blocked, func(ctx context.Context) (browsercontract.Page, error) {
		return e.liveInputLocation(ctx, anchor.Frame, blocked)
	})
	if err != nil {
		return browsercontract.LiveInputResult{}, errors.Join(browsercontract.ErrOutcomeUnknown, err)
	}
	result := browsercontract.LiveInputResult{Page: page}
	if input.FocusedInput && page.URL == anchor.Frame.URL+anchor.Frame.Fragment {
		result.Focus, _ = e.focusAfterInput(ctx, anchor.Frame, nextFocus, input)
	}
	return result, nil
}

func (e *engine) preflightLiveInput(ctx context.Context, frame frameInfo, input browsercontract.LiveInput) error {
	switch input.Kind {
	case "pointer_click", "pointer_down", "pointer_drag":
		if err := e.checkLiveClick(ctx, frame, input.X, input.Y); err != nil {
			return err
		}
		if input.Kind == "pointer_drag" {
			return e.checkLiveClick(ctx, frame, input.ToX, input.ToY)
		}
	case "insert_text", "clipboard_paste", "key":
		var check struct {
			Allowed bool   `json:"allowed"`
			URL     string `json:"url"`
		}
		script := liveFocusScript + "(" + strconv.Quote(input.Key) + ")"
		if err := e.evaluateLiveDocument(ctx, frame, script, &check); err != nil {
			return err
		}
		if !check.Allowed {
			return browsercontract.ErrBlocked
		}
		if check.URL != "" {
			return e.network.validateURL(ctx, check.URL)
		}
	}
	return nil
}

func (e *engine) checkLiveClick(ctx context.Context, frame frameInfo, x, y int) error {
	var hit struct {
		Allowed bool   `json:"allowed"`
		URL     string `json:"url"`
	}
	script := manualClickScript + "(" + strconv.Itoa(x) + "," + strconv.Itoa(y) + ")"
	if err := e.evaluateLiveDocument(ctx, frame, script, &hit); err != nil {
		return err
	}
	if !hit.Allowed {
		return browsercontract.ErrBlocked
	}
	if hit.URL != "" {
		return e.network.validateURL(ctx, hit.URL)
	}
	return nil
}

func (e *engine) copyLiveSelection(ctx context.Context, doc frameInfo, frame browsercontract.LiveFrame) (browsercontract.LiveInputResult, error) {
	var selection struct {
		Blocked bool    `json:"blocked"`
		Text    *string `json:"text"`
	}
	if err := e.evaluateLiveDocument(ctx, doc, liveCopyScript, &selection); err != nil {
		return browsercontract.LiveInputResult{}, err
	}
	if selection.Blocked || selection.Text != nil && !validLiveText(*selection.Text) {
		return browsercontract.LiveInputResult{}, browsercontract.ErrBlocked
	}
	if _, err := e.validateLiveFrame(ctx, frame); err != nil {
		return browsercontract.LiveInputResult{}, err
	}
	return browsercontract.LiveInputResult{ClipboardText: selection.Text}, nil
}

func (e *engine) evaluateLiveDocument(ctx context.Context, frame frameInfo, script string, result any) error {
	world := e.manualWorld
	if world.id == 0 || world.frame != frame.ID || world.loader != frame.Loader {
		var fresh struct {
			ID int `json:"executionContextId"`
		}
		if err := e.pageCommand(ctx, "Page.createIsolatedWorld", map[string]string{
			"frameId": frame.ID, "worldName": "sprout-live-input",
		}, &fresh); err != nil {
			return err
		}
		world = liveDocumentWorld{frame: frame.ID, loader: frame.Loader, id: fresh.ID}
		e.manualWorld = world
	}
	err := e.evaluate(ctx, world.id, script, result)
	if errors.Is(err, errContextChanged) {
		e.manualWorld = liveDocumentWorld{}
		return browsercontract.ErrStale
	}
	return err
}

func (e *engine) dispatchLiveInput(ctx context.Context, input browsercontract.LiveInput) error {
	switch input.Kind {
	case "pointer_click", "scroll":
		return e.dispatchManualInput(ctx, browsercontract.ManualInput{
			Kind: input.Kind, X: input.X, Y: input.Y, DeltaX: input.DeltaX, DeltaY: input.DeltaY,
		})
	case "pointer_drag":
		return e.dragLivePointer(ctx, input)
	case "insert_text", "clipboard_paste":
		return e.pageCommand(ctx, "Input.insertText", map[string]string{"text": input.Text}, nil)
	case "key":
		for _, kind := range []string{"keyDown", "keyUp"} {
			if err := e.pageCommand(ctx, "Input.dispatchKeyEvent", map[string]any{
				"type": kind, "key": input.Key, "code": input.Key, "windowsVirtualKeyCode": liveKeys[input.Key],
			}, nil); err != nil {
				return err
			}
		}
		return nil
	default:
		return browsercontract.ErrInvalid
	}
}

func (e *engine) dragLivePointer(ctx context.Context, input browsercontract.LiveInput) error {
	dispatch := func(ctx context.Context, kind string, x, y, buttons int) error {
		return e.pageCommand(ctx, "Input.dispatchMouseEvent", map[string]any{
			"type": kind, "x": x, "y": y, "button": "left", "buttons": buttons, "clickCount": 1,
		}, nil)
	}
	if err := dispatch(ctx, "mousePressed", input.X, input.Y, 1); err != nil {
		return err
	}
	lastX, lastY := input.X, input.Y
	const steps = 4
	for step := 1; step <= steps; step++ {
		x := input.X + (input.ToX-input.X)*step/steps
		y := input.Y + (input.ToY-input.Y)*step/steps
		if x == lastX && y == lastY {
			continue
		}
		if err := dispatch(ctx, "mouseMoved", x, y, 1); err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 300*time.Millisecond)
			defer cancel()
			return errors.Join(err, dispatch(cleanup, "mouseReleased", lastX, lastY, 0))
		}
		lastX, lastY = x, y
	}
	return dispatch(ctx, "mouseReleased", input.ToX, input.ToY, 0)
}

func (e *engine) liveInputLocation(ctx context.Context, before frameInfo, blocked uint64) (browsercontract.Page, error) {
	current, err := e.topFrame(ctx)
	if err != nil {
		return browsercontract.Page{}, err
	}
	if current.ID == "" || current.Loader == "" || current.URL == "" {
		return browsercontract.Page{}, browsercontract.ErrStale
	}
	if current.URL != before.URL {
		if err := e.checkDocumentURL(ctx, current.URL); err != nil {
			return browsercontract.Page{}, err
		}
	}
	var page browsercontract.Page
	const location = "({url: location.href, title: document.title.slice(0, 300)})"
	if err := e.evaluateLiveDocument(ctx, current, location, &page); err != nil {
		return browsercontract.Page{}, err
	}
	if e.documents.blockedCount.Load() != blocked {
		return browsercontract.Page{}, browsercontract.ErrBlocked
	}
	if page.URL != current.URL+current.Fragment {
		return browsercontract.Page{}, browsercontract.ErrStale
	}
	return page, nil
}

// The snippets run in the top document's isolated world. Committed text is
// passed to Input.insertText as data. No snippet accesses the host clipboard.
const liveElementChecks = `
	const visible = el => el.getClientRects().length > 0 &&
		getComputedStyle(el).visibility === "visible" && !el.closest('[inert], [aria-hidden="true"]');
	const sensitiveWords = /password|passcode|one[\s_-]*time|(?:^|[^a-z])(?:otp|2fa|mfa|pin|cvv|cvc)(?:$|[^a-z])|verification[\s_-]*code|security[\s_-]*code|credit[\s_-]*card|密码|口令|验证码|一次性|动态码|安全码|银行卡/i;
	const sensitive = el => {
		if (!el || el.getRootNode() !== document || el.closest('iframe, frame, object, embed')) return true;
		for (let node = el; node; node = node.parentElement) {
			if (node.matches('input[type="password"], input[type="file"], [data-sensitive], [data-private]')) return true;
			const autocomplete = node.getAttribute("autocomplete") || "";
			if (/(?:^|\s)(?:current-password|new-password|one-time-code|cc-[\w-]+)(?:\s|$)/i.test(autocomplete)) return true;
			for (const attr of ["id", "name", "aria-label", "title", "placeholder"]) {
				if (sensitiveWords.test(node.getAttribute(attr) || "")) return true;
			}
			if (node.labels && Array.from(node.labels).some(label => sensitiveWords.test(label.innerText))) return true;
			const labelIDs = node.getAttribute("aria-labelledby");
			if (labelIDs?.trim().split(/\s+/, 16).some(id => sensitiveWords.test(document.getElementById(id)?.textContent || ""))) return true;
		}
		return false;
	};
	const editable = el => !el.readOnly && !el.matches(":disabled") &&
		(el.isContentEditable || el.localName === "textarea" || (el.localName === "input" && inputTypes.has(el.type)));
`

const liveFocusScript = `((key) => {
` + elementHelpers + liveElementChecks + `
	const active = document.activeElement;
	if (!active || !visible(active) || sensitive(active)) return {allowed: false};
	if (!key || key === "Backspace" || key === "Delete") return {allowed: editable(active)};
	if (key !== "Enter") return {allowed: true};
	let target = active;
	if (editable(active) && active.localName === "input" && active.form) {
		const submit = Array.from(active.form.elements).find(el => el.type === "submit" || el.type === "image");
		if (submit) target = submit;
	}
	if (clickIsBlocked(target) || sensitive(target)) return {allowed: false};
	const href = target.closest("a[href]")?.href;
	const action = target.form && (target.hasAttribute("formaction") ? target.formAction : target.form.action);
	return {allowed: true, url: href?.baseVal || href || action || ""};
})`

const liveCopyScript = `(() => {
` + elementHelpers + liveElementChecks + `
	const maxCharacters = 16384;
	const active = document.activeElement;
	if (active && sensitive(active)) return {blocked: true};
	if (active && (active.localName === "input" || active.localName === "textarea")) {
		if (!visible(active) || (active.localName === "input" && !inputTypes.has(active.type))) return {blocked: true};
		const start = active.selectionStart, end = active.selectionEnd;
		if (start === null || end === null || end <= start) return {};
		if (end - start > maxCharacters) return {blocked: true};
		return {text: active.value.slice(start, end)};
	}
	const selection = document.getSelection();
	if (!selection || selection.isCollapsed) return {};
	if (selection.rangeCount !== 1) return {blocked: true};
	const range = selection.getRangeAt(0);
	const root = range.commonAncestorContainer;
	if (root.getRootNode() !== document) return {blocked: true};
	const inspect = node => {
		const el = node.nodeType === Node.ELEMENT_NODE ? node : node.parentElement;
		return el && visible(el) && !sensitive(el);
	};
	if (!inspect(root)) return {blocked: true};
	const walker = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT);
	let visited = 0;
	while (walker.nextNode()) {
		if (++visited > 2048) return {blocked: true};
		if (range.intersectsNode(walker.currentNode) && !inspect(walker.currentNode)) return {blocked: true};
	}
	const value = selection.toString();
	return value.length > maxCharacters ? {blocked: true} : {text: value};
})()`
