package chromium

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	"golang.org/x/image/draw"
	"image"
	"image/png"
	"math"
	"time"
)

func targetError(reason string) error {
	switch reason {
	case "covered":
		return contract.ErrCovered
	case "not_visible":
		return contract.ErrNotVisible
	case "disabled":
		return contract.ErrDisabled
	case "not_editable":
		return contract.ErrNotEditable
	case "moving":
		return contract.ErrMoving
	case "blocked":
		return contract.ErrBlocked
	default:
		return contract.ErrStale
	}
}

// maskedImage hides marked private controls and embedded documents. The page's
// original styles and the user's preview remain unchanged after capture.
func (e *engine) maskedImage(ctx context.Context) (media.ModelImage, error) {
	var ignored any
	err := e.evaluate(ctx, e.world, `(()=>{const s=document.createElement('style');s.textContent='input[type=password],input[autocomplete*=password],input[autocomplete*=one-time-code],input[autocomplete^=cc-],[data-private],[data-sensitive],iframe,frame,object,embed{visibility:hidden!important}';document.documentElement.append(s);globalThis.sproutCaptureMask=s;return true})()`, &ignored)
	if err != nil {
		return media.ModelImage{}, err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = e.evaluate(cleanup, e.world, `(()=>{globalThis.sproutCaptureMask?.remove();delete globalThis.sproutCaptureMask;return true})()`, &ignored)
	}()
	data, _, err := e.capturePNG(ctx)
	if err != nil {
		return media.ModelImage{}, err
	}
	// Keep model crops, container bounds, pixel checks and DOM hit tests in
	// the same CSS coordinate space even when the viewer receives a 2x PNG.
	if size := e.documents.viewport; size.Scale() != 1 {
		source, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return media.ModelImage{}, err
		}
		scaled := image.NewRGBA(image.Rect(0, 0, size.Width, size.Height))
		draw.BiLinear.Scale(scaled, scaled.Bounds(), source, source.Bounds(), draw.Src, nil)
		var buffer bytes.Buffer
		if err := png.Encode(&buffer, scaled); err != nil {
			return media.ModelImage{}, err
		}
		data = buffer.Bytes()
	}
	img, _, err := media.PrepareModelImage(data)
	return img, err
}

func (e *engine) ObservationImage(ctx context.Context) (media.ModelImage, error) {
	release, err := e.enter(ctx)
	if err != nil {
		return media.ModelImage{}, err
	}
	defer release()
	before, err := e.topFrame(ctx)
	if err != nil {
		return media.ModelImage{}, err
	}
	if before.Loader != e.loader {
		return media.ModelImage{}, contract.ErrStale
	}
	if err = e.checkDocumentURL(ctx, before.URL); err != nil {
		return media.ModelImage{}, err
	}
	img, err := e.maskedImage(ctx)
	if err != nil {
		return img, err
	}
	after, err := e.topFrame(ctx)
	if err != nil {
		return media.ModelImage{}, err
	}
	if before != after {
		return media.ModelImage{}, contract.ErrStale
	}
	return img, nil
}

// ActTarget keeps ordinary references on the existing validated input path.
// Only an absent reference may fall back to visual grounding, never a covered
// or disabled target, a policy refusal or an uncertain dispatched operation.
func (e *engine) ActTarget(ctx context.Context, a contract.Action) (contract.Page, error) {
	if a.Ref != "" {
		var page contract.Page
		var err error
		if a.Kind == "click" {
			page, err = e.Click(ctx, a.Ref)
		} else {
			page, err = e.Type(ctx, a.Ref, a.Text)
		}
		if err == nil || !errors.Is(err, contract.ErrStale) || errors.Is(err, contract.ErrOutcomeUnknown) || a.Look == "" {
			return page, err
		}
	}
	if a.Look == "" || a.Ground == nil {
		return contract.Page{}, contract.ErrUnsupported
	}
	if contract.OrdinaryInput(ctx) {
		return contract.Page{}, contract.ErrBlocked
	}
	release, err := e.enter(ctx)
	if err != nil {
		return contract.Page{}, err
	}
	defer release()
	blocked := e.documents.blockedCount.Load()
	resolved, err := e.resolveVisualTarget(ctx, a, blocked, false)
	if err != nil {
		return contract.Page{}, err
	}
	x, y := resolved.X, resolved.Y
	if err = e.guardInput(ctx, blocked); err != nil {
		return contract.Page{}, err
	}
	if a.Step == nil {
		if err = e.releaseMouse(ctx); err != nil {
			return contract.Page{}, errors.Join(contract.ErrOutcomeUnknown, err)
		}
	}
	e.forgetObservation()
	if a.Step != nil {
		err = e.dispatchVisualStep(ctx, *a.Step, x, y)
	} else if a.Kind == "click" {
		err = e.dispatchClick(ctx, x, y)
	} else {
		if a.Text == "" {
			for _, kind := range []string{"keyDown", "keyUp"} {
				if err = e.pageCommand(ctx, "Input.dispatchKeyEvent", map[string]any{"type": kind, "key": "Backspace", "code": "Backspace", "windowsVirtualKeyCode": 8}, nil); err != nil {
					break
				}
			}
		} else {
			err = e.pageCommand(ctx, "Input.insertText", map[string]string{"text": a.Text}, nil)
		}
	}
	if err != nil {
		return contract.Page{}, errors.Join(contract.ErrOutcomeUnknown, err)
	}
	return e.confirmInput(ctx, blocked)
}

type visualTarget struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
	Index   int    `json:"index"`
	X, Y    float64
}

// resolveVisualTarget only resolves a target when prepare=true; it never focuses,
// types or clicks. Callers hold the engine lease across grounding and DOM checks.
func (e *engine) resolveVisualTarget(ctx context.Context, a contract.Action, blocked uint64, prepare bool) (visualTarget, error) {
	var err error
	within := -1
	if a.Within != "" {
		var ok bool
		within, ok = e.refs[a.Within]
		if !ok {
			return visualTarget{}, contract.ErrStale
		}
	} else {
		if _, err = e.inspect(ctx, "", blocked); err != nil {
			return visualTarget{}, err
		}
	}
	before, err := e.topFrame(ctx)
	if err != nil {
		return visualTarget{}, err
	}
	if before.Loader != e.loader {
		return visualTarget{}, contract.ErrStale
	}
	var scope struct {
		Bounds json.RawMessage `json:"bounds"`
	}
	if err = e.evaluate(ctx, e.world, visualSnapshotScript+fmt.Sprintf("(%d)", within), &scope); err != nil {
		return visualTarget{}, err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		var ignored any
		_ = e.evaluate(cleanup, e.world, `(()=>{delete globalThis.sproutVisualTargets;delete globalThis.sproutVisualWithin;delete globalThis.sproutVisualViewport;delete globalThis.sproutVisualSignature;return true})()`, &ignored)
	}()
	description := a.Look
	if within >= 0 {
		description += "\n仅定位此容器范围内的目标（截图 CSS 像素矩形）：" + string(scope.Bounds)
	}
	img, err := e.maskedImage(ctx)
	if err != nil {
		return visualTarget{}, err
	}
	result, err := a.Ground(ctx, img, description)
	if err != nil {
		return visualTarget{}, err
	}
	switch result.Status {
	case "not_visible":
		return visualTarget{}, contract.ErrNotVisible
	case "ambiguous":
		return visualTarget{}, contract.ErrAmbiguous
	case "unsupported":
		return visualTarget{}, contract.ErrUnsupported
	case "ok":
	default:
		return visualTarget{}, contract.ErrUnsupported
	}
	if result.X < 0 || result.X > 1000 || result.Y < 0 || result.Y > 1000 {
		return visualTarget{}, contract.ErrInvalid
	}
	after, err := e.topFrame(ctx)
	if err != nil {
		return visualTarget{}, err
	}
	if before != after {
		return visualTarget{}, contract.ErrStale
	}
	current, err := e.maskedImage(ctx)
	if err != nil {
		return visualTarget{}, err
	}
	x := float64(result.X) * float64(img.Width-1) / 1000
	y := float64(result.Y) * float64(img.Height-1) / 1000
	if !samePointPixels(img, current, int(math.Round(x)), int(math.Round(y))) {
		return visualTarget{}, contract.ErrMoving
	}
	var target visualTarget
	actionKind := a.Kind
	if actionKind == "fill" {
		actionKind = "type"
	}
	kind, _ := json.Marshal(actionKind)
	if err = e.evaluate(ctx, e.world, visualTargetScript+fmt.Sprintf("(%f,%f,%s,%t)", x, y, kind, prepare), &target); err != nil {
		return visualTarget{}, err
	}
	if !target.Allowed {
		return visualTarget{}, targetError(target.Reason)
	}

	target.X, target.Y = x, y
	return target, nil
}

func samePointPixels(a, b media.ModelImage, x, y int) bool {
	if a.Width != b.Width || a.Height != b.Height {
		return false
	}
	first, _, err := image.Decode(bytes.NewReader(a.Data))
	if err != nil {
		return false
	}
	second, _, err := image.Decode(bytes.NewReader(b.Data))
	if err != nil {
		return false
	}
	for yy := max(0, y-8); yy < min(a.Height, y+9); yy++ {
		for xx := max(0, x-8); xx < min(a.Width, x+9); xx++ {
			r, g, bl, al := first.At(xx, yy).RGBA()
			r2, g2, b2, a2 := second.At(xx, yy).RGBA()
			if r != r2 || g != g2 || bl != b2 || al != a2 {
				return false
			}
		}
	}
	return true
}

const visualSnapshotScript = `((within)=>{
 const signature=e=>[e.tagName,e.getAttribute('role'),e.getAttribute('aria-label'),e.getAttribute('href'),e.getAttribute('type'),e.getAttribute('name'),e.getAttribute('disabled'),e.getAttribute('aria-disabled'),e.getAttribute('for'),e.getAttribute('formaction'),e.getAttribute('formmethod'),e.form?.action,e.form?.method,(e.innerText||'').slice(0,1000),e.value].join('|');
 const rect=e=>JSON.stringify(e.getBoundingClientRect().toJSON());
 globalThis.sproutVisualSignature=signature;
 globalThis.sproutVisualTargets=new Map(Array.from(document.querySelectorAll('*')).slice(0,10000).map(e=>[e,{rect:rect(e),signature:signature(e)}]));
 globalThis.sproutVisualViewport=[scrollX,scrollY,innerWidth,innerHeight].join('|');
 globalThis.sproutVisualWithin=within>=0?globalThis.sproutObservation?.[within]:null;
 return {bounds:globalThis.sproutVisualWithin?.getBoundingClientRect().toJSON()||null};
})`
const visualTargetScript = `((x,y,kind,prepare)=>{` + elementHelpers + ordinaryChecks + `
 if(globalThis.sproutVisualViewport!==[scrollX,scrollY,innerWidth,innerHeight].join('|'))return {reason:'moving'};
 const hit=document.elementFromPoint(x,y);if(!hit)return {reason:'not_visible'};
 if(globalThis.sproutVisualWithin&&!globalThis.sproutVisualWithin.contains(hit))return {reason:'not_visible'};
 if(hit.closest('iframe,frame,object,embed,[data-private],[data-sensitive]'))return {reason:'blocked'};
 const surface=hit.closest('label,input,button,textarea,select,a[href],[role=button],[contenteditable=true]')||hit;
 const el=surface.localName==='label'?surface.control:surface;
 if(!el)return {reason:'not_visible'};
 for(const node of [hit,surface,el]){const saved=globalThis.sproutVisualTargets?.get(node);if(!saved||saved.rect!==JSON.stringify(node.getBoundingClientRect().toJSON())||saved.signature!==globalThis.sproutVisualSignature(node))return {reason:'moving'};}
 if(unsafeControl(el)||clickIsBlocked(el))return {reason:'blocked'};
 if(el.matches(':disabled')||el.closest('[inert],[aria-disabled=true]'))return {reason:'disabled'};
 if(kind==='type'){
  if(roleOf(el)!=='textbox'||el.readOnly)return {reason:'not_editable'};
  if(!prepare){el.focus({preventScroll:true});if(document.activeElement!==el)return {reason:'not_editable'};
  if(el.isContentEditable){const r=document.createRange();r.selectNodeContents(el);const s=getSelection();s.removeAllRanges();s.addRange(r);}else el.select();}
 }
 const nodes=globalThis.sproutObservation||(globalThis.sproutObservation=[]);let index=nodes.indexOf(el);if(index<0){index=nodes.length;nodes.push(el);}
 return {allowed:true,index};
})`
