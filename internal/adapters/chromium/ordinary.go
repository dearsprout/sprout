package chromium

// This is a deliberately narrow classification. Unknown controls, POST forms,
// credentials and writes still require individual approval. Search semantics
// are inferred from live DOM, not from model arguments. Dispatch repeats it.
const ordinaryChecks = `
 const unsafeControl=el=>el.closest('[data-sensitive], [data-private]') || el.matches('input[type=password],input[type=file]') || /password|one-time-code|cc-/i.test(el.autocomplete||'');
 const textControl=el=>el.localName==='textarea'||(el.localName==='input'&&['text','search'].includes(el.type));
 const unsafeIntent=el=>/购买|支付|下单|发送|发布|删除|登录|注册|订阅|付款|purchase|checkout|pay\b|send\b|post\b|delete|sign.?in|subscribe/i.test([el.localName==='textarea'?'':el.innerText,el.type==='submit'?el.value:'',el.getAttribute('aria-label'),el.name].filter(Boolean).join(' '));
 const ordinaryScriptSearch=(el,kind,key,modifiers=[])=>{
  // Anonymous script-rendered search pages often have no HTML form. Require
  // independent page search metadata plus one visible text control and one
  // nearby submit button. No hostname, brand, or model-supplied label is trusted.
  const description=document.querySelector('meta[name="description" i]')?.content||'';
  const searchPage=!!document.querySelector('link[rel="search"][type="application/opensearchdescription+xml"]')||/搜索引擎|search engine/i.test(description);
  if(!searchPage || unsafeIntent(el))return false;
  const risky=Array.from(document.querySelectorAll('input[type=password],input[type=file],[autocomplete*=password],[autocomplete*=one-time-code],[autocomplete^=cc-]'));
  if(risky.some(e=>e.getClientRects().length && getComputedStyle(e).visibility!=='hidden'))return false;
  const visible=e=>!!roleOf(e);
  const fields=Array.from(document.querySelectorAll('input,textarea,[contenteditable=true]')).filter(visible);
  if(fields.length!==1 || !textControl(fields[0]) || unsafeControl(fields[0]) || fields[0].form)return false;
  const field=fields[0];
  for(let p=field.parentElement,depth=0;p && p!==document.body && depth<6;p=p.parentElement,depth++){
   const buttons=Array.from(p.querySelectorAll('button,input[type=submit]')).filter(visible);
   if(buttons.length!==1)continue;
   const button=buttons[0];
   if(button.type!=='submit'||button.form||unsafeControl(button)||unsafeIntent(button)||clickIsBlocked(button))return false;
   if(kind==='type')return el===field;
   if(kind==='press')return el===field&&key==='Enter'&&modifiers.length===0;
   return kind==='click'&&el===button;
  }
  return false;
 };
 const ordinaryReason=(el,kind,key,modifiers=[])=>{
  if(unsafeControl(el))return 'sensitive_control';
  if(unsafeIntent(el))return 'sensitive_intent';
  if(kind==='click' && el.localName==='a'){
   if(clickIsBlocked(el))return 'click_blocked';
   try {const u=new URL(el.href);if(u.origin!==location.origin)return 'cross_origin_link';if(/logout|signout|delete|remove|purchase|checkout|unsubscribe/i.test(u.pathname+u.search))return 'mutating_link';}catch{return 'invalid_link';}
  }
  const form=el.form;
  if(form){
   if((form.method||'get').toLowerCase()!=='get')return 'non_get_form';
   if(form.querySelector('input[type=password],input[type=file]'))return 'sensitive_form';
   try{if(new URL(el.formAction||form.action||location.href).origin!==location.origin)return 'cross_origin_form';}catch{return 'invalid_form';}
  }
  if(ordinaryTarget(el,kind,key,modifiers))return 'ordinary';
  return form?'unrecognized_search_form':'unrecognized_script_control';
 };
 const ordinaryTarget=(el,kind,key,modifiers=[])=>{
  if(unsafeControl(el) || unsafeIntent(el))return false;
  if(kind==='click' && el.localName==='a' && !clickIsBlocked(el)) {
   try {const u=new URL(el.href);return u.origin===location.origin && !/logout|signout|delete|remove|purchase|checkout|unsubscribe/i.test(u.pathname+u.search);}catch{return false;}
  }
  const form=el.form;
  if(!form)return ordinaryScriptSearch(el,kind,key,modifiers);
  if((form.method||'get').toLowerCase()!=='get' || form.querySelector('input[type=password],input[type=file]'))return false;
  try{if(new URL(el.formAction||form.action||location.href).origin!==location.origin)return false;}catch{return false;}
  const search=form.getAttribute('role')==='search'||!!form.querySelector('input[type=search]')||!!form.querySelector('[name=q],[name=wd],[name=query]');
  if(!search || clickIsBlocked(el))return false;
  if(kind==='press'&&(key!=='Enter'||modifiers.length!==0))return false;
  if(kind==='type'||kind==='press')return textControl(el) && (el.type==='search' || ['q','wd','query','search','keyword'].includes(el.name) || form.getAttribute('role')==='search' && Array.from(form.elements).filter(textControl).length===1);
  return (el.localName==='button'&&el.type==='submit')||(el.localName==='input'&&el.type==='submit');
 };
`
