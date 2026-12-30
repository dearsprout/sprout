package chromium

// These runtime snippets run in an isolated world. Only generated reference
// indexes and a constant action name enter them, never model or page text.
const elementHelpers = `
	const text = value => (value || "").trim();
	const inputTypes = new Set(["text", "search", "url", "email", "tel"]);
	const clickInputTypes = new Set(["button", "submit", "reset", "checkbox", "radio"]);
	const boxes = el => Array.from(el.getClientRects()).filter(r=>r.width>0 && r.height>0);
 const visibleStyle = el => {
  if (!el?.isConnected || getComputedStyle(el).visibility !== 'visible') return false;
  for(let p=el;p;p=p.parentElement) if(getComputedStyle(p).opacity==='0')return false;
  return true;
 };
 const surfaces = el => [el,...Array.from(el.localName==='input'&&clickInputTypes.has(el.type)?el.labels||[]:[]).filter(l=>l.control===el)]
  .filter(e=>visibleStyle(e)&&boxes(e).length>0);
 const roleOf = el => {
        if (!el.isConnected || surfaces(el).length === 0 ||
            el.matches(":disabled") || el.closest('[inert], [aria-disabled="true"]')) return "";
		const tag = el.localName;
		if (tag === "input") {
			if (inputTypes.has(el.type)) return el.readOnly ? "" : "textbox";
			if (!clickInputTypes.has(el.type)) return "";
			return el.type === "checkbox" || el.type === "radio" ? el.type : "button";
		}
		if (tag === "textarea") return el.readOnly ? "" : "textbox";
		if (tag === "a" && el.hasAttribute("href")) return "link";
		if (tag === "button") return "button";
		if (tag === "select") return "combobox";
        if(tag === "img")return "img";
		if (el.isContentEditable) return "textbox";
		const role = el.getAttribute("role");
		if (["button","link","option","menuitem"].includes(role)) return role;
        // JS autocomplete commonly uses clickable li/div nodes rather than anchors.
        const label=text(el.innerText);
        if (label && label.length<=180 && !el.querySelector('a[href],button,input,textarea,[role=option]') &&
            (el.hasAttribute('onclick') || (tag==='li' && getComputedStyle(el).cursor==='pointer'))) return "button";
        return "";
	};
	const clickIsBlocked = el => {
		const anchor = el.closest("a[href]");
		const baseTarget = document.querySelector("base[target]")?.target;
		const form = el.form;
		const target = anchor?.target || el.formTarget || form?.target || baseTarget;
		const href = anchor?.href || (form && (el.formAction || form.action));
		return (target && ["_parent","_top"].includes(String(target.baseVal ?? target).toLowerCase())) ||
			anchor?.hasAttribute("download") || (href && !/^https?:/i.test(href.baseVal ?? href));
	};
`

const observeScript = `(allowPartial => {
` + elementHelpers + `
	const loading = document.readyState === "loading";
	if (loading && !allowPartial) return {ready: false};
	const maxElements = 60;
	const maxText = 10000;
	const elements = [];
	const nodes = globalThis.sproutObservation || [];
	const body = text(document.body?.innerText);
	let truncated = body.length > maxText;
	const candidates = Array.from(document.querySelectorAll(
		'img, a[href], button, input, textarea, select, [role=button], [role=link], [role=option], [role=menuitem], [onclick], li, [contenteditable=true], [contenteditable="plaintext-only"]'
 )).slice(0,2000);
    const focus=document.activeElement;
    const focusRect=focus && roleOf(focus)==='textbox' ? focus.getBoundingClientRect() : null;
    const priority=el=>{
      if(el===focus)return 0;
      const role=roleOf(el);if(!role)return 4;
      const r=el.getBoundingClientRect();
      const visible=r.bottom>0&&r.top<innerHeight&&r.right>0&&r.left<innerWidth;
      const near=focusRect&&r.top>=focusRect.top&&r.top<focusRect.bottom+360&&r.right>focusRect.left&&r.left<focusRect.right;
      if(near&&visible&&(role==='option'||role==='button'||role==='link'))return 1;
      return visible?2:3;
    };
    const priorities=new Map(candidates.map(el=>[el,priority(el)]));
    candidates.sort((a,b)=>priorities.get(a)-priorities.get(b));
	for (let i = 0; i < candidates.length && i < 2000; i++) {
		const el = candidates[i];
		const role = roleOf(el);
		if (!role) continue;
		if (elements.length === maxElements) {
			truncated = true;
			break;
		}
		const label = text(el.getAttribute("aria-label")) ||
			text(el.labels?.[0]?.innerText) || text(el.innerText) ||
			text(el.getAttribute("placeholder")) || text(el.getAttribute("title")) ||
			(role === "button" && el.localName === "input" ? text(el.value) : "") ||
			(role === "link" ? text(el.getAttribute("href")) : "");
		let index=nodes.indexOf(el);if(index<0){index=nodes.length;nodes.push(el);}
		elements.push({index,role, name: label.slice(0, 180),href:el.localName==='a'?el.href:undefined,image_url:el.localName==='img'?(el.currentSrc||el.src):undefined});
	}
	if (loading && !body && !elements.some(el => el.role !== "img")) return {ready: false};
	globalThis.sproutObservation = nodes;
	return {
		ready: true, loading, url: location.href, title: document.title.slice(0, 300),
		text: body.slice(0, maxText), elements, truncated: truncated || candidates.length >= 2000
	};
})`

const actionScript = `((index, kind, ordinaryOnly, signature, reviewed) => {
` + elementHelpers + ordinaryChecks + approvalEvidenceScript + `
	const el = globalThis.sproutObservation?.[index];
	const role = el && roleOf(el);
	if (!el?.isConnected) return {reason:'stale_reference'};
 if (el.matches(':disabled') || el.closest('[inert], [aria-disabled="true"]')) return {reason:'disabled'};
 if(kind==='type' && el.readOnly)return {reason:'not_editable'};
 if (!role) return {reason:'not_visible'};
 if (!approvedTarget(el,kind,ordinaryOnly,signature,reviewed)) return {blocked: true};
	if (kind === "type") {
		if (role !== "textbox" || el.readOnly) return {reason:"not_editable"};
        el.scrollIntoView({block:"nearest",inline:"nearest",behavior:"instant"});
        const rect=el.getBoundingClientRect();
        const hit=document.elementFromPoint(rect.x+rect.width/2,rect.y+rect.height/2);
        if(hit!==el&&!el.contains(hit))return {reason:"covered"};
		el.focus({preventScroll: true});
		if (document.activeElement !== el) return {reason:"not_editable"};
		if (el.isContentEditable) {
			const range = document.createRange();
			range.selectNodeContents(el);
			const selection = document.getSelection();
			selection.removeAllRanges();
			selection.addRange(range);
		} else {
			el.select();
		}
		return {allowed: true};
	}
	if (clickIsBlocked(el)) return {blocked: true};
	const candidates=surfaces(el);
 if(!candidates.length)return {reason:'not_visible'};
 candidates[0].scrollIntoView({block: "center", inline: "nearest", behavior: "instant"});
	// Inline links can wrap into several line boxes. The bounding-box center
	// can hit the line gap or a sibling, even though the node remains current.
	// Choose a real fragment and verify the topmost target before dispatch.
	for (const surface of candidates) for (const rect of boxes(surface).slice(0, 64)) {
		const left = Math.max(rect.left, 0), top = Math.max(rect.top, 0);
		const right = Math.min(rect.right, innerWidth), bottom = Math.min(rect.bottom, innerHeight);
		if (right <= left || bottom <= top) continue;
		for (const [fx, fy] of [[.5,.5],[.25,.5],[.75,.5],[.5,.25],[.5,.75]]) {
			const x = left + (right-left)*fx, y = top + (bottom-top)*fy;
			const hit = document.elementFromPoint(x, y);
			if (surface === hit || surface.contains(hit)) {
    // A label may be rebound by page script. Recheck its native association.
    if(surface!==el && surface.control!==el)return {reason:'stale_reference'};
    if(hit?.closest('a[href],button,input,select,textarea') &&
       hit.closest('a[href],button,input,select,textarea')!==el && surface!==el)continue;
    return {allowed: true, x, y};
   }
		}
	}
	return {reason: "covered"};
})`

const manualClickScript = `((x, y) => {
` + elementHelpers + `
	const hit = document.elementFromPoint(x, y);
	if (!hit) return {allowed: false};
	const control = hit.closest("input, button, select, textarea, label") || hit;
	const input = control.localName === "label" ? control.control : control;
	const kind = input?.localName === "input" ? input.type : "";
	if (hit.closest("iframe, frame, object, embed") ||
		kind === "file" || kind === "password" ||
		clickIsBlocked(hit) || clickIsBlocked(input || control)) return {allowed: false};
	const href = hit.closest("a[href]")?.href;
	return {allowed: true, url: href?.baseVal || href || ""};
})`
