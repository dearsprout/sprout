// Runs in the opaque child. Only bounded, non-executable diagnostics cross
// the frame boundary. Sample after both fonts and the query bridge settle.
(() => {
 const nextFrame=requestAnimationFrame.bind(window);
 const canvas = document.createElement('canvas').getContext('2d', {willReadFrequently:true});
 canvas.canvas.width = canvas.canvas.height = 1;
 function rgba(value) {
   canvas.clearRect(0,0,1,1);
   canvas.fillStyle = value;
   canvas.fillRect(0,0,1,1);
   return [...canvas.getImageData(0,0,1,1).data].map(x=>x/255);
 }
 function over(a,b) { return [0,1,2].map(i=>a[i]*a[3]+b[i]*(1-a[3])); }
 function luminance(color) {
   const [r,g,b] = color.map(v=>v<=.04045?v/12.92:((v+.055)/1.055)**2.4);
   return .2126*r+.7152*g+.0722*b;
 }
 function contrast(el,style) {
   const bg=[];
   for(let n=el; n; n=n.parentElement) {
     const s=getComputedStyle(n);
     if(s.backgroundImage!=='none') return true;
     bg.push(rgba(s.backgroundColor));
     if(bg.at(-1)[3]===1) break;
   }
   const base=bg.reverse().reduce((c,x)=>over(x,c),document.documentElement.dataset.theme==='dark'?[0,0,0]:[1,1,1]);
   const fg=rgba(style.color); fg[3]*=Number(style.opacity);
   const a=luminance(base),b=luminance(over(fg,base)),size=parseFloat(style.fontSize);
   const threshold=(size>=24 || (size>=18.66&&Number(style.fontWeight)>=700))?3:4.5;
   return (Math.max(a,b)+.05)/(Math.min(a,b)+.05)>=threshold;
 }
 function inspect() {
   const small=[],contrastIssues=[],obscured=[];
   const root = getComputedStyle(document.documentElement);
   const top = parseFloat(root.getPropertyValue('--sprout-safe-top')) || 0;
   const bottom = parseFloat(root.getPropertyValue('--sprout-safe-bottom')) || 0;
   for(const el of document.body.querySelectorAll('*')) {
     const r=el.getBoundingClientRect();
     if(!r.width || !r.height || !el.checkVisibility({opacityProperty:true,visibilityProperty:true}))continue;
     const id=el.localName+(el.id?'#'+el.id:'.'+String(el.className).slice(0,60));
     const text=[...el.childNodes].some(n=>n.nodeType===3 && n.nodeValue.trim());
     const style=getComputedStyle(el);
     const dock=el.closest('body.sp-immersive > .sp-dock');
     const dockControl=dock && (text || el.matches('button,input,select,textarea,a[href],[role=button],[role=tab]'));
     if ((dock ? dockControl : style.position==='fixed'||style.position==='sticky') && r.right>0 && r.left<innerWidth && r.bottom>0 && r.top<innerHeight && obscured.length<40) {
       const edges=[];
       if (top && r.top<top) edges.push('top');
       if (bottom && r.bottom>innerHeight-bottom) edges.push('bottom');
       if (edges.length) obscured.push(id+' '+style.position+' '+edges.join('/'));
     }
     const clickable=el.matches('button,input,textarea,select,summary,a[href],label[for],[role=button],[role=tab],[onclick],[tabindex="0"]')||el.onclick;
     if(clickable && !el.matches('label[for]:not(:has(input))')) {
       const rect=el.matches('input[type=checkbox],input[type=radio]')&&el.labels?.[0]?.getBoundingClientRect()||r;
       if((rect.width<36||rect.height<36)&&small.length<40)small.push(id+' '+Math.round(rect.width)+'×'+Math.round(rect.height));
     }
     if(contrastIssues.length<40 && !el.disabled){
       if((text||el.value)&&!contrast(el,style))contrastIssues.push(id);
       if(el.placeholder&&!el.value&&!contrast(el,getComputedStyle(el,'::placeholder')))contrastIssues.push(id+'::placeholder');
     }
   }
   return {type:'diagnostics',obscured,small,contrast:contrastIssues,overflow:Math.max(0,document.documentElement.scrollWidth-innerWidth)};
 }
 // The first paint has already been captured. Probe the largest visible
 // vertical scroller in this disposable frame without dispatching clicks.
 function scrollEnd() {
   let scroller=null, area=0;
   for(const el of [document.scrollingElement,...document.querySelectorAll('body,body *')]){
     if(!el || el.scrollHeight<=el.clientHeight+1 || el.clientHeight<80)continue;
     const root=el===document.scrollingElement;
     if(!root&&!/^(auto|scroll)$/.test(getComputedStyle(el).overflowY))continue;
     const r=el.getBoundingClientRect();
     const size=root?innerWidth*innerHeight:
       Math.max(0,Math.min(innerWidth,r.right)-Math.max(0,r.left))*Math.max(0,Math.min(innerHeight,r.bottom)-Math.max(0,r.top));
     if(size>area){scroller=el;area=size;}
   }
   if(scroller)scroller.scrollTo({top:scroller.scrollHeight,behavior:'instant'});
   return scroller;
 }
 function coveredTail(scroller){
   if(!scroller.scrollTop || scroller.scrollHeight-scroller.clientHeight-scroller.scrollTop>2)return false;
   const bottom=Math.min(innerHeight,scroller.getBoundingClientRect().bottom);
   for(const el of scroller.querySelectorAll('*')){
     if(!el.matches('button,a[href],input,select,textarea,[role=button]')&&
       ![...el.childNodes].some(n=>n.nodeType===3&&n.nodeValue.trim()))continue;
     const r=el.getBoundingClientRect();
     if(!r.width||!r.height||r.bottom<innerHeight-200||r.top>=bottom)continue;
     const x=(r.left+r.right)/2,y=Math.min(r.bottom-1,bottom-1);
     const stack=document.elementsFromPoint(x,y);
     if(!stack.includes(el))continue;
     for(let hit=stack[0];hit&&!hit.contains(el)&&!el.contains(hit);hit=hit.parentElement){
       if(['fixed','sticky'].includes(getComputedStyle(hit).position))return true;
     }
   }
   return false;
 }
 addEventListener('message',e=>{
   if(e.source!==parent||e.data?.inspect!==true)return;
   const result=inspect();
   let scroller;
   try { scroller=scrollEnd(); } catch { /* Optional evidence only. */ }
   if(!scroller){parent.postMessage(result,'*');return;}
   nextFrame(()=>nextFrame(()=>{
     try { result.tailCovered=coveredTail(scroller); }
     finally { parent.postMessage(result,'*'); }
   }));
 });
})();
