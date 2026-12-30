package chromium

import (
	"context"
	"encoding/json"
	"time"
)

// Send script text as data. Only the opaque child can turn it into a classic
// script, subject to the page's CSP. No Runtime.evaluate of submitted code.
func (e *engine) samplePage(ctx context.Context, script string) (int, error) {
	text, err := json.Marshal(script)
	if err != nil {
		return 0, err
	}
	if err := e.previewEvaluate(ctx, `preview.sampleHeight=0;
	document.querySelector('iframe').contentWindow.postMessage({type:'sample',script:`+string(text)+`},'*');true`, nil); err != nil {
		return 0, err
	}
	for {
		var height int
		if err := e.previewEvaluate(ctx, "preview.sampleHeight", &height); err != nil {
			return 0, err
		}
		if height > 0 {
			return height, nil
		}
		if err := pause(ctx, 20*time.Millisecond); err != nil {
			return 0, err
		}
	}
}

const sampleHost = `;
addEventListener('message',e=>{
 if(e.source!==document.querySelector('iframe')?.contentWindow || e.data?.type!=='sample-ready')return;
 if(Number.isSafeInteger(e.data.height)&&e.data.height>0){
   preview.sampleHeight=e.data.height;
   previewChanged('sample');
 }
});`

const sampleChild = `;
addEventListener('securitypolicyviolation',e=>{
 if(e.effectiveDirective.startsWith('script-src'))parent.postMessage({type:'error',message:'sample_script: '+e.effectiveDirective+' blocked by CSP'},'*');
});
addEventListener('message',e=>{
 if(e.source!==parent || e.data?.type!=='sample' || typeof e.data.script!=='string')return;
 if(e.data.script){
   const node=document.createElement('script');
   node.textContent=e.data.script;
   document.head.appendChild(node);
   node.remove();
 }
 scrollTo({top:0,left:0,behavior:'instant'});
 // The shared paint check runs after the script and again after expansion.
 parent.postMessage({type:'sample-ready',height:document.documentElement.scrollHeight},'*');
});`
