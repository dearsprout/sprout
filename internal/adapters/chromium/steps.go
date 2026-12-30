package chromium

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

// ExecuteStep uses native input after validating the currently observed DOM.
// It never runs model-authored JavaScript in the page.
func (e *engine) ExecuteStep(ctx context.Context, s b.Step, ground b.Grounder) (b.Page, error) {
	if !s.Valid() {
		return b.Page{}, b.ErrInvalid
	}
	if s.Kind == "drag" {
		return e.dragStep(ctx, s, ground)
	}
	if s.Look != "" && s.Kind != "fill" && s.Kind != "click" {
		return e.ActTarget(ctx, b.Action{Kind: s.Kind, Look: s.Look, Within: s.Within, Ground: ground, Step: &s})
	}
	if s.Kind == "navigate" {
		return e.Navigate(ctx, s.URL)
	}
	if s.Kind == "back" || s.Kind == "forward" || s.Kind == "reload" {
		return e.NavigateHistory(ctx, s.Kind)
	}
	if (s.Kind == "click" && (s.Button == "" || s.Button == "left") && s.Count <= 1) || (s.Kind == "fill" && s.Mode != "append" && s.Entry != "typing") {
		kind := s.Kind
		if kind == "fill" {
			kind = "type"
		}
		return e.ActTarget(ctx, b.Action{Kind: kind, Ref: s.Ref, Look: s.Look, Within: s.Within, Text: s.Text, Ground: ground})
	}
	if s.Look != "" {
		return e.ActTarget(ctx, b.Action{Kind: s.Kind, Look: s.Look, Within: s.Within, Ground: ground, Step: &s})
	}
	release, err := e.enter(ctx)
	if err != nil {
		return b.Page{}, err
	}
	defer release()
	blocked := e.documents.blockedCount.Load()
	if s.Kind == "mouse_up" || s.Kind == "mouse_move" {
		if !e.pointer.held {
			return b.Page{}, b.ErrInvalid
		}
		if err = e.guardInput(ctx, blocked); err != nil {
			return b.Page{}, err
		}
		err = e.dispatchVisualStep(ctx, s, e.pointer.x, e.pointer.y)
		if err != nil {
			return b.Page{}, errors.Join(b.ErrOutcomeUnknown, err)
		}
		return e.confirmInput(ctx, blocked)
	}
	if s.Kind != "wait" {
		if err = e.releaseMouse(ctx); err != nil {
			return b.Page{}, errors.Join(b.ErrOutcomeUnknown, err)
		}
	}

	if s.Kind == "wait" {
		return e.waitStep(ctx, s, blocked)
	}
	index := -1
	if s.Ref != "" {
		var ok bool
		index, ok = e.refs[s.Ref]
		if !ok {
			return b.Page{}, b.ErrStale
		}
	}
	raw, _ := json.Marshal(s)
	var t struct {
		Allowed bool   `json:"allowed"`
		Reason  string `json:"reason"`
		X, Y    float64
		Checked bool `json:"checked"`
		Noop    bool `json:"noop"`
	}
	approval := b.TargetApproval(ctx)
	signature, _ := json.Marshal(approval.Signature)
	if err = e.evaluate(ctx, e.world, stepTargetScript+fmt.Sprintf("(%d,%s,%t,%s,%t)", index, raw, b.OrdinaryInput(ctx), signature, approval.AllowReviewed), &t); err != nil {
		return b.Page{}, err
	}
	if !t.Allowed {
		return b.Page{}, targetError(t.Reason)
	}
	if err = e.guardInput(ctx, blocked); err != nil {
		return b.Page{}, err
	}
	switch s.Kind {
	case "click", "set_checked":
		if !t.Noop {
			err = e.dispatchClicks(ctx, t.X, t.Y, s.Button, s.Count)
		}
	case "fill":
		if s.Text == "" && s.Mode != "append" {
			err = e.stepKey(ctx, "Backspace", nil)
		} else if s.Entry == "typing" {
			for _, r := range s.Text {
				if err = e.pageCommand(ctx, "Input.dispatchKeyEvent", map[string]any{"type": "char", "text": string(r)}, nil); err != nil {
					break
				}
			}
		} else if s.Text == "" && s.Mode != "append" {
			err = e.stepKey(ctx, "Backspace", nil)
		} else {
			err = e.pageCommand(ctx, "Input.insertText", map[string]string{"text": s.Text}, nil)
		}
	case "select":
		var ok bool
		// The node, option and document are rechecked immediately before the native
		// select change. This fixed host snippet cannot read unrelated page data.
		err = e.evaluate(ctx, e.world, selectStepScript+fmt.Sprintf("(%d,%s)", index, strconv.Quote(s.Value)), &ok)
		if err == nil && !ok {
			err = b.ErrStale
		}
	case "press":
		before := e.documents.tabIDs()
		if err = e.stepKey(ctx, s.Key, s.Modifiers); err == nil {
			err = e.waitForInputEffects(ctx, before)
		}
	case "hover":
		err = e.pageCommand(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": t.X, "y": t.Y, "button": "none"}, nil)
	case "scroll":
		err = e.scrollStep(ctx, s, t.X, t.Y)
	default:
		return b.Page{}, b.ErrUnsupported
	}
	if err != nil {
		return b.Page{}, errors.Join(b.ErrOutcomeUnknown, err)
	}
	if s.Kind == "scroll" {
		if err = e.waitForPaint(ctx); err != nil {
			return b.Page{}, errors.Join(b.ErrOutcomeUnknown, err)
		}
	}
	return e.confirmInput(ctx, blocked)
}

func (e *engine) waitForPaint(ctx context.Context) error {
	var settled bool
	return e.evaluate(ctx, e.world, `new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(()=>resolve(true))))`, &settled)
}

func (e *engine) stepKey(ctx context.Context, key string, mods []string) error {
	mask := 0
	for _, m := range mods {
		switch m {
		case "Alt":
			mask |= 1
		case "Control":
			mask |= 2
		case "Meta":
			mask |= 4
		case "Shift":
			mask |= 8
		}
	}
	codes := map[string]int{"Enter": 13, "Tab": 9, "Escape": 27, "Backspace": 8, "Delete": 46, "Space": 32, "ArrowLeft": 37, "ArrowUp": 38, "ArrowRight": 39, "ArrowDown": 40, "Home": 36, "End": 35, "PageUp": 33, "PageDown": 34}
	for _, kind := range []string{"keyDown", "keyUp"} {
		p := map[string]any{"type": kind, "key": key, "modifiers": mask}
		if code := codes[key]; code != 0 {
			p["windowsVirtualKeyCode"] = code
		}
		if kind == "keyDown" && mask&6 == 0 {
			if key == "Enter" {
				p["text"] = "\r"
			} else if key == "Space" {
				p["text"] = " "
			} else if len([]rune(key)) == 1 {
				p["text"] = key
			}
		}
		if err := e.pageCommand(ctx, "Input.dispatchKeyEvent", p, nil); err != nil {
			return err
		}
	}
	return nil
}

func (e *engine) waitStep(ctx context.Context, s b.Step, blocked uint64) (b.Page, error) {
	duration := time.Duration(s.TimeoutMS) * time.Millisecond
	if duration == 0 {
		duration = 5 * time.Second
	}
	waitCtx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	index := -1
	if s.Ref != "" {
		var ok bool
		index, ok = e.refs[s.Ref]
		if !ok {
			return b.Page{}, b.ErrStale
		}
	}
	for {
		var visible bool
		script := fmt.Sprintf(`(()=>{const e=%s;return !!e&&e.isConnected&&getComputedStyle(e).visibility==='visible'&&Array.from(e.getClientRects()).some(r=>r.width>0&&r.height>0)})()`, fmt.Sprintf("globalThis.sproutObservation?.[%d]", index))
		if s.Text != "" {
			script = `(()=>{const text=` + strconv.Quote(s.Text) + `;return Array.from(document.querySelectorAll('body *')).some(e=>e.children.length===0&&!e.closest('input,textarea,[data-private],[data-sensitive]')&&e.textContent.includes(text)&&getComputedStyle(e).visibility==='visible'&&Array.from(e.getClientRects()).some(r=>r.width>0&&r.height>0))})()`
		}
		if err := e.guardInput(ctx, blocked); err != nil {
			return b.Page{}, err
		}
		if err := e.evaluate(ctx, e.world, script, &visible); err != nil {
			return b.Page{}, err
		}
		if visible == (s.Condition == "visible") {
			return e.inspect(ctx, "", blocked)
		}
		if err := pause(waitCtx, 100*time.Millisecond); err != nil {
			if ctx.Err() != nil {
				return b.Page{}, ctx.Err()
			}
			return b.Page{}, b.ErrConditionNotMet
		}
	}
}

const stepTargetScript = `((index,a,ordinaryOnly,signature,reviewed)=>{` + elementHelpers + ordinaryChecks + approvalEvidenceScript + `
 const el=index>=0?globalThis.sproutObservation?.[index]:null;
 if(index>=0&&!el?.isConnected)return {reason:'stale_reference'};
 if(el&&(unsafeControl(el)||el.closest('iframe,frame,object,embed,[data-private],[data-sensitive]')))return {reason:'blocked'};
 if(el&&(el.matches(':disabled')||el.closest('[inert],[aria-disabled=true]')))return {reason:'disabled'};
 if((ordinaryOnly||signature)&&(!el||!approvedTarget(el,a.kind==='fill'?'type':a.kind,ordinaryOnly,signature,reviewed,a.key,a.modifiers)))return {reason:'blocked'};
 if(el&&(!visibleStyle(el)||!boxes(el).length))return {reason:'not_visible'};
 if(a.kind==='set_checked'&&!(el?.matches('input[type=checkbox],input[type=radio]')))return {reason:'not_editable'};
 if(a.kind==='set_checked'&&el.type==='radio'&&!a.checked)return {reason:'not_editable'};
 if(a.kind==='select'&&!(el?.localName==='select'&&Array.from(el.options).some(o=>o.value===a.value&&!o.disabled)))return {reason:'not_editable'};
 if(a.kind==='fill'&&(!el||roleOf(el)!=='textbox'||el.readOnly))return {reason:'not_editable'};
 if(a.kind==='press'&&!el&&unsafeControl(document.activeElement))return {reason:'blocked'};
 if(el)el.scrollIntoView({block:'nearest',inline:'nearest',behavior:'instant'});
 const rect=el?.getBoundingClientRect();const x=rect?Math.max(0,Math.min(innerWidth-1,rect.x+rect.width/2)):innerWidth/2;
 const y=rect?Math.max(0,Math.min(innerHeight-1,rect.y+rect.height/2)):innerHeight/2;
 if(el){const hit=document.elementFromPoint(x,y);if(hit!==el&&!el.contains(hit))return {reason:'covered'};}
 if(el&&(a.kind==='fill'||a.kind==='press'||a.kind==='select')){el.focus({preventScroll:true});if(document.activeElement!==el)return {reason:'not_editable'};}
 if(a.kind==='fill'){
  if(el.isContentEditable){const r=document.createRange();r.selectNodeContents(el);if(a.mode==='append')r.collapse(false);const s=getSelection();s.removeAllRanges();s.addRange(r);}
  else if(a.mode==='append')el.setSelectionRange(el.value.length,el.value.length);else el.select();
 }
 return {allowed:true,x,y,noop:a.kind==='set_checked'&&el.checked===a.checked};
})`
const selectStepScript = `((i,value)=>{const e=globalThis.sproutObservation?.[i];if(!e?.isConnected||e.localName!=='select'||e.disabled||!Array.from(e.options).some(o=>o.value===value&&!o.disabled))return false;e.value=value;e.dispatchEvent(new Event('input',{bubbles:true}));e.dispatchEvent(new Event('change',{bubbles:true}));return true})`
