package chromium

import "github.com/dearsprout/sprout/internal/shared/dom"

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func (e *engine) InspectAction(ctx context.Context, a b.Action) (dom.PreparedTarget, error) {
	release, err := e.enter(ctx)
	if err != nil {
		return dom.PreparedTarget{}, err
	}
	defer release()
	index, found := e.refs[a.Ref]
	if !found {
		if a.Look == "" {
			return dom.PreparedTarget{}, b.ErrStale
		}
		if a.Ground == nil {
			return dom.PreparedTarget{}, b.ErrUnsupported
		}
		resolved, err := e.resolveVisualTarget(ctx, a, e.documents.blockedCount.Load(), true)
		if err != nil {
			return dom.PreparedTarget{}, err
		}
		index = resolved.Index
		a.Ref = e.refPrefix + strconv.Itoa(index)
		e.refs[a.Ref] = index
	}
	frame, err := e.topFrame(ctx)
	if err != nil {
		return dom.PreparedTarget{}, err
	}
	if frame.Loader != e.loader {
		return dom.PreparedTarget{}, b.ErrStale
	}
	if err = e.checkOrigin(frame.URL); err != nil {
		return dom.PreparedTarget{}, err
	}
	var result struct {
		Evidence  dom.ActionEvidence `json:"evidence"`
		Signature string             `json:"signature"`
		PageURL   string             `json:"page_url"`
		PageTitle string             `json:"page_title"`
		Error     string             `json:"error"`
	}
	kind, _ := json.Marshal(a.Kind)
	step, _ := json.Marshal(a.Step)
	script := `((i,kind,step)=>{` + elementHelpers + ordinaryChecks + approvalEvidenceScript + `
 const el=globalThis.sproutObservation?.[i];
 if(!el?.isConnected)return {error:'stale_reference'};
 if(!visibleStyle(el)||!surfaces(el).length)return {error:'not_visible'};
 if(el.matches(':disabled')||el.closest('[inert],[aria-disabled=true]'))return {error:'disabled'};
 return {evidence:approvalEvidence(el,kind,step?.key,step?.modifiers),signature:approvalSignature(el,kind,step?.key,step?.modifiers),page_url:location.href,page_title:document.title.slice(0,300)};
})` + fmt.Sprintf("(%d,%s,%s)", index, kind, step)
	if err = e.evaluate(ctx, e.world, script, &result); err != nil {
		return dom.PreparedTarget{}, err
	}
	if result.Error != "" {
		return dom.PreparedTarget{}, targetError(result.Error)
	}
	telemetry.Logger(ctx).InfoContext(ctx, "browser action classification", "operation", a.Kind, "ref", a.Ref, "classification", result.Evidence.Classification, "reason", result.Evidence.Reason, "tag", result.Evidence.Tag, "role", result.Evidence.Role, "input_type", result.Evidence.InputType, "form_method", result.Evidence.FormMethod, "has_sensitive_fields", result.Evidence.HasSensitiveFields)
	return dom.PreparedTarget{Evidence: result.Evidence, Ref: a.Ref, Signature: result.Signature, PageURL: result.PageURL, PageTitle: result.PageTitle}, nil
}

// Shared by preparation and the final input snippets. No live values, cookies,
// arbitrary outerHTML or model-authored script are included.
const approvalEvidenceScript = `
 const approvalEvidence=(el,kind,key,modifiers=[])=>{
  const clip=(v,n=240)=>String(v||'').slice(0,n);
  const form=el.form||el.closest('form');
  const sensitiveFields=!!form?.querySelector('input[type=password],input[type=file],[autocomplete*=one-time-code],[autocomplete^=cc-]');
  const searchForm=!!form&&(form.getAttribute('role')==='search'||!!form.querySelector('input[type=search]')||(!!form.querySelector('[name=q],[name=wd],[name=query]')&&/搜索|查找|search|find/i.test(form.innerText||'')));
  const reason=ordinaryReason(el,kind,key,modifiers);
  const hard=unsafeControl(el)||unsafeIntent(el)||sensitiveFields||clickIsBlocked(el)||
    (!!form&&(el.getAttribute('formmethod')||form.method||'get').toLowerCase()!=='get'&&!searchForm)||
    reason==='mutating_link'||!['click','type','select','press','set_checked'].includes(kind);
  const ordinary=!hard&&reason==='ordinary';
  return {operation:kind,tag:el.localName,role:roleOf(el)||el.getAttribute('role')||'',
    input_type:el.localName==='input'?el.type:'',text:unsafeControl(el)||el.isContentEditable?'':clip(['input','textarea'].includes(el.localName)?Array.from(el.labels||[]).map(l=>l.innerText).join(' '):el.innerText),
    aria_label:clip(el.getAttribute('aria-label')),placeholder:clip(el.getAttribute('placeholder')),
    id:clip(el.id,120),class:clip(el.getAttribute('class')),name:clip(el.name,120),content_editable:el.isContentEditable,
    form_method:form?(el.getAttribute('formmethod')||form.method||'get').toLowerCase():'',
    form_action:form?clip(el.getAttribute('formaction')?el.formAction:form.action,2048):'',has_sensitive_fields:sensitiveFields,
    href:el.localName==='a'?clip(el.href,2048):'',visible:!!surfaces(el).length,disabled:el.matches(':disabled')||!!el.closest('[inert],[aria-disabled=true]'),
    classification:hard?'sensitive':ordinary?'ordinary':'review',reason:hard?'sensitive_control_or_effect':reason};
 };
 const approvalSignature=(el,kind,key,modifiers=[])=>JSON.stringify([approvalEvidence(el,kind,key,modifiers),key||null,modifiers,location.href,el.getAttribute('aria-expanded'),el.getAttribute('type'),el.getAttribute('href'),el.form?.action,el.getAttribute('formaction')]);
 const approvedTarget=(el,kind,ordinaryOnly,signature,reviewed,key,modifiers=[])=>{
  if(signature&&approvalSignature(el,kind,key,modifiers)!==signature)return false;
  if(!ordinaryOnly)return true;
  return ordinaryTarget(el,kind,key,modifiers)||(signature&&reviewed&&approvalEvidence(el,kind,key,modifiers).classification!=='sensitive');
 };
`
