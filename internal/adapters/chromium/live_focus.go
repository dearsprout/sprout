package chromium

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
)

var _ browsercontract.LiveFocusEngine = (*engine)(nil)

func (e *engine) InspectLiveFocus(ctx context.Context, frame browsercontract.LiveFrame, focusID string) (browsercontract.LiveFocusView, error) {
	release, err := e.enter(ctx)
	if err != nil {
		return browsercontract.LiveFocusView{}, err
	}
	defer release()

	anchor, err := e.validateLiveFrame(ctx, frame)
	if err != nil {
		if !errors.Is(err, browsercontract.ErrStale) || focusID == "" {
			return browsercontract.LiveFocusView{}, err
		}
		// The latest delivered frame can be stale following a scroll or
		// navigation. Check the binding in the current top document.
		current, err := e.topFrame(ctx)
		if err != nil {
			return browsercontract.LiveFocusView{}, err
		}
		var view browsercontract.LiveFocusView
		err = e.liveFocus(ctx, current, focusCommand{Operation: "inspect", ID: focusID, CandidateID: recorderr.NewID()}, &view)
		return view, err
	}

	var view browsercontract.LiveFocusView
	err = e.liveFocus(ctx, anchor.Frame, focusCommand{
		Operation: "inspect", ID: focusID, CandidateID: recorderr.NewID(),
		Width:  min(frame.Width, int(math.Ceil(anchor.Viewport.ClientWidth))),
		Height: min(frame.Height, int(math.Ceil(anchor.Viewport.ClientHeight))),
	}, &view)
	if err != nil {
		return browsercontract.LiveFocusView{}, err
	}
	if _, err := e.validateLiveFrame(ctx, frame); err != nil {
		return browsercontract.LiveFocusView{}, err
	}
	return view, nil
}

type focusCommand struct {
	Operation   string `json:"operation"`
	CandidateID string `json:"candidateId,omitempty"`
	ID          string `json:"id,omitempty"`
	Text        string `json:"text,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Key         string `json:"key,omitempty"`
	X           int    `json:"x,omitempty"`
	Y           int    `json:"y,omitempty"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
	TargetURL   string `json:"targetUrl,omitempty"`
}

type focusReply struct {
	Status string                     `json:"status"`
	Focus  *browsercontract.LiveFocus `json:"focus"`
}

func (e *engine) liveFocus(ctx context.Context, doc frameInfo, cmd focusCommand, dst any) error {
	args, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	return e.evaluateLiveDocument(ctx, doc, liveFocusCommandScript+"("+string(args)+")", dst)
}

func (e *engine) prepareFocusedInput(ctx context.Context, doc frameInfo, input browsercontract.LiveInput) (string, error) {
	cmd := focusCommand{Operation: "check", ID: input.FocusID}
	var next string
	switch {
	case input.Kind == "pointer_click":
		next = recorderr.NewID()
		cmd = focusCommand{Operation: "press", ID: next, X: input.X, Y: input.Y}
	case input.Kind == "key" && input.Key == "Tab":
		next = recorderr.NewID()
	}
	if input.Kind == "scroll" || input.Kind == "pointer_drag" {
		return "", nil
	}
	if cmd.Operation == "check" && cmd.ID == "" {
		return next, nil
	}
	var reply focusReply
	if err := e.liveFocus(ctx, doc, cmd, &reply); err != nil {
		return "", err
	}
	if reply.Status == "stale" {
		return "", browsercontract.ErrStaleFocus
	}
	return next, nil
}

func (e *engine) dispatchFocusedInput(ctx context.Context, doc frameInfo, input browsercontract.LiveInput) error {
	cmd := focusCommand{Operation: "edit", ID: input.FocusID, Kind: input.Kind, Text: input.Text, Key: input.Key}
	if input.Key == "Enter" {
		var target struct {
			Allowed bool   `json:"allowed"`
			URL     string `json:"url"`
		}
		if err := e.evaluateLiveDocument(ctx, doc, liveFocusScript+"("+strconv.Quote(input.Key)+")", &target); err != nil {
			return err
		}
		if !target.Allowed {
			return browsercontract.ErrBlocked
		}
		if target.URL != "" {
			if err := e.network.validateURL(ctx, target.URL); err != nil {
				return err
			}
		}
		cmd.TargetURL = target.URL
	}
	var reply focusReply
	err := e.liveFocus(ctx, doc, cmd, &reply)
	if err != nil {
		return errors.Join(browsercontract.ErrOutcomeUnknown, err)
	}
	switch reply.Status {
	case "applied":
		return nil
	case "stale":
		return browsercontract.ErrStaleFocus
	default:
		return browsercontract.ErrBlocked
	}
}

func (e *engine) focusAfterInput(ctx context.Context, doc frameInfo, next string, input browsercontract.LiveInput) (*browsercontract.LiveFocus, error) {
	cmd := focusCommand{Operation: "describe", ID: input.FocusID}
	switch {
	case input.Kind == "pointer_click":
		cmd = focusCommand{Operation: "after_press", ID: next}
	case input.Kind == "key" && input.Key == "Tab":
		cmd = focusCommand{Operation: "after_tab", ID: next}
	}
	if cmd.ID == "" {
		return nil, nil
	}
	var reply focusReply
	err := e.liveFocus(ctx, doc, cmd, &reply)
	return reply.Focus, err
}

func editsFocusedField(input browsercontract.LiveInput) bool {
	return input.Kind == "insert_text" || input.Kind == "clipboard_paste" ||
		input.Kind == "key" && input.FocusID != "" && input.Key != "Tab" && input.Key != "Escape"
}

// The isolated world holds only live DOM node identities and opaque IDs.
// The renderer mutation and identity/selection checks run in one task.
const liveFocusCommandScript = `(cmd => {
` + elementHelpers + liveElementChecks + `
	const store = globalThis.__sproutLiveFocus ??= {binding: null, pending: null, epoch: 0};
	if (!store.listening) {
		const invalidate = () => { store.epoch++; store.binding = null; };
		for (const event of ["focusout", "focusin"]) document.addEventListener(event, invalidate, true);
		for (const event of ["pagehide", "popstate", "hashchange"]) addEventListener(event, invalidate, true);
		store.listening = true;
	}
	const textControl = el => el && (el.localName === "input" || el.localName === "textarea") &&
		editable(el) && visible(el) && !sensitive(el) && typeof el.selectionStart === "number";
	const inputMode = el => {
		const allowed = ["text", "search", "email", "url", "tel", "numeric", "decimal"];
		return allowed.includes(el.inputMode) ? el.inputMode : allowed.includes(el.type) ? el.type : "text";
	};
	const describe = binding => {
		if (!binding) return null;
		const hint = binding.node.enterKeyHint;
		const r = binding.node.getBoundingClientRect();
		const focus = {id: binding.id, inputMode: inputMode(binding.node), bounds: {
			x: Math.floor(r.left), y: Math.floor(r.top),
			width: Math.ceil(r.right)-Math.floor(r.left), height: Math.ceil(r.bottom)-Math.floor(r.top)
		}};
		if (["enter", "done", "go", "next", "previous", "search", "send"].includes(hint)) focus.enterKeyHint = hint;
		return focus;
	};
	const bound = () => {
		const b = store.binding;
		return b && b.id === cmd.id && b.href === location.href && b.epoch === store.epoch &&
			b.node === document.activeElement && textControl(b.node) ? b : null;
	};
	const at = (x, y) => {
		const hit = document.elementFromPoint(x, y);
		return hit?.closest("label")?.control ?? hit;
	};
	const rectangle = (element, control) => {
		if (!visible(element) || sensitive(element) || getComputedStyle(element).opacity === "0") return null;
		const bounds = element.getBoundingClientRect();
		let left = Math.max(0, bounds.left), right = Math.min(cmd.width, bounds.right);
		let top = Math.max(0, bounds.top), bottom = Math.min(cmd.height, bounds.bottom);
		for (let parent = element.parentElement; parent && parent !== document.body; parent = parent.parentElement) {
			const style = getComputedStyle(parent);
			if (style.overflowX === "visible" && style.overflowY === "visible") continue;
			const outer = parent.getBoundingClientRect();
			if (style.overflowX !== "visible") {
				const origin = outer.left + parent.clientLeft;
				left = Math.max(left, origin);
				right = Math.min(right, origin + parent.clientWidth);
			}
			if (style.overflowY !== "visible") {
				const origin = outer.top + parent.clientTop;
				top = Math.max(top, origin);
				bottom = Math.min(bottom, origin + parent.clientHeight);
			}
		}
		// Pointer events use integer image coordinates. Ceil both ends
		// of each half-open interval to retain the last hittable pixel.
		const x = Math.ceil(left), y = Math.ceil(top), endX = Math.ceil(right), endY = Math.ceil(bottom);
		if (endX <= x || endY <= y || at((x + endX - 1) / 2, (y + endY - 1) / 2) !== control) return null;
		return {x, y, width: endX - x, height: endY - y, inputMode: inputMode(control)};
	};
	const inspect = () => {
		const editables = [];
		if (cmd.width && cmd.height) {
			const controls = document.querySelectorAll("input, textarea");
			for (let i = 0; i < Math.min(controls.length, 256) && editables.length < 16; i++) {
				const node = controls[i];
				if (!textControl(node)) continue;
				const field = rectangle(node, node);
				if (field) editables.push(field);
				const labels = node.labels;
				for (let n = 0; labels && n < Math.min(4, labels.length) && editables.length < 16; n++) {
					const label = rectangle(labels[n], node);
					if (label) editables.push(label);
				}
			}
		}
		const active = !!bound();
		if (cmd.candidateId) {
			const node = document.activeElement, old = store.binding;
			if (!textControl(node)) store.binding = null;
			else if (!old || old.node !== node || old.epoch !== store.epoch || old.href !== location.href)
				store.binding = {id: cmd.candidateId, node, epoch: store.epoch, href: location.href};
		}
		return {editables, active, focus: describe(store.binding)};
	};
	const after = () => {
		const node = document.activeElement;
		const pending = store.pending;
		store.pending = null;
		store.binding = null;
		if (cmd.operation === "after_press" &&
			(!pending || pending.id !== cmd.id || pending.node !== node || pending.href !== location.href))
			return {focus: null};
		if (!textControl(node)) return {focus: null};
		const binding = {id: cmd.id, node, epoch: store.epoch, href: location.href};
		store.binding = binding;
		return {focus: describe(binding)};
	};
	const edit = () => {
		const binding = bound();
		if (!binding) return {status: "stale"};
		const node = binding.node;
		if (cmd.kind === "key") {
			const allowed = node.dispatchEvent(new KeyboardEvent("keydown", {key: cmd.key, bubbles: true, cancelable: true, composed: true}));
			if (!allowed) return {status: "applied"};
			if (!bound()) return {status: "stale"};
		}
		let start = node.selectionStart, end = node.selectionEnd;
		const selectionMatches = (a, b) => node.selectionStart === a && node.selectionEnd === b;
		const initialStart = start, initialEnd = end;
		const segments = () => new Intl.Segmenter(undefined, {granularity: "grapheme"}).segment(node.value);
		let text = cmd.text ?? "";
		let inputType = cmd.kind === "clipboard_paste" ? "insertFromPaste" : "insertText";
		switch (cmd.key) {
		case "Backspace":
			if (start === end && start > 0) {
				const previous = segments().containing(start - 1);
				start = previous.index;
				end = previous.index + previous.segment.length;
			}
			inputType = "deleteContentBackward";
			break;
		case "Delete":
			if (start === end && end < node.value.length) {
				const next = segments().containing(end);
				start = next.index;
				end = next.index + next.segment.length;
			}
			inputType = "deleteContentForward";
			break;
		case "ArrowLeft":
		case "ArrowRight":
		case "Home":
		case "End": {
			let caret = start;
			if (cmd.key === "ArrowLeft" && start === end && start > 0) caret = segments().containing(start - 1).index;
			if (cmd.key === "ArrowRight") {
				caret = end;
				if (start === end && end < node.value.length) {
					const next = segments().containing(end);
					caret = next.index + next.segment.length;
				}
			}
			if (cmd.key === "Home") caret = 0;
			if (cmd.key === "End") caret = node.value.length;
			node.setSelectionRange(caret, caret);
			return {status: "applied"};
		}
		case "Enter":
			if (node.localName === "textarea") {
				text = "\n";
				inputType = "insertLineBreak";
			} else {
				const submit = node.form && Array.from(node.form.elements).find(el => el.type === "submit" || el.type === "image");
				const target = submit || node;
				const action = target.form && (target.hasAttribute("formaction") ? target.formAction : target.form.action);
				if (clickIsBlocked(target) || sensitive(target) || (action || "") !== (cmd.targetUrl ?? ""))
					return {status: "blocked"};
				if (submit) submit.click();
				else if (node.form) node.form.requestSubmit();
				return {status: "applied"};
			}
			break;
		case undefined:
			break;
		default:
			return {status: "applied"};
		}
		if (node.maxLength >= 0 && node.value.length - (end - start) + text.length > node.maxLength) return {status: "blocked"};
		if (!text && start === end) return {status: "applied"};
		const details = {bubbles: true, composed: true, inputType, data: text || null};
		const priorValue = node.value;
		if (!node.dispatchEvent(new InputEvent("beforeinput", {...details, cancelable: true}))) return {status: "applied"};
		if (!bound() || !selectionMatches(initialStart, initialEnd) || node.value !== priorValue) return {status: "stale"};
		node.setRangeText(text, start, end, "end");
		node.dispatchEvent(new InputEvent("input", details));
		return {status: "applied"};
	};
	switch (cmd.operation) {
	case "inspect": return inspect();
	case "describe": return {focus: describe(bound())};
	case "check": return {status: bound() ? "applied" : "stale"};
	case "press":
		store.binding = null;
		store.pending = {id: cmd.id, node: at(cmd.x ?? 0, cmd.y ?? 0), href: location.href};
		return {status: "applied"};
	case "after_press":
	case "after_tab": return after();
	case "edit": return edit();
	default: return {status: "blocked"};
	}
})`
