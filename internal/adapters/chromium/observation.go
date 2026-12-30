package chromium

import (
	"context"
	"encoding/json"
	"fmt"
	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"strings"
)

func (e *engine) Observe(ctx context.Context, o b.Observation) (b.Page, error) {
	if !o.Valid() {
		return b.Page{}, b.ErrInvalid
	}
	release, err := e.enter(ctx)
	if err != nil {
		return b.Page{}, err
	}
	defer release()
	if o.View == "element" {
		idx, ok := e.refs[o.Ref]
		if !ok {
			return b.Page{}, b.ErrStale
		}
		before, err := e.topFrame(ctx)
		if err != nil {
			return b.Page{}, err
		}
		if before.Loader != e.loader {
			return b.Page{}, b.ErrStale
		}
		if err = e.checkDocumentURL(ctx, before.URL); err != nil {
			return b.Page{}, err
		}
		fields := o.Fields
		if len(fields) == 0 {
			fields = []string{"text", "value", "href", "image_url", "role", "name", "state"}
		}
		raw, _ := json.Marshal(fields)
		var detail struct {
			Error string         `json:"error"`
			Data  map[string]any `json:"data"`
		}
		if err = e.evaluate(ctx, e.world, elementReadScript+fmt.Sprintf("(%d,%s)", idx, raw), &detail); err != nil {
			return b.Page{}, err
		}
		if detail.Error != "" {
			return b.Page{}, targetError(detail.Error)
		}
		return b.Page{URL: before.URL, Details: detail.Data}, nil
	}
	page, err := e.inspect(ctx, "", e.documents.blockedCount.Load())
	if err != nil {
		return page, err
	}
	if o.Query != "" {
		lines := []string{}
		for _, line := range strings.Split(page.Text, "\n") {
			if strings.Contains(strings.ToLower(line), strings.ToLower(o.Query)) {
				lines = append(lines, line)
			}
		}
		page.Text = strings.Join(lines, "\n")
	}
	if o.View == "text" {
		page.Elements = nil
	}
	return page, nil
}

const elementReadScript = `((index,fields)=>{` + elementHelpers + ordinaryChecks + `
 const e=globalThis.sproutObservation?.[index];if(!e?.isConnected)return {error:'stale_reference'};
 if(unsafeControl(e)||e.closest('iframe,frame,object,embed,[data-private],[data-sensitive]'))return {error:'blocked'};
 const all={text:(e.innerText||e.textContent||'').slice(0,16384),value:('value'in e?e.value:null),href:e.href||null,image_url:e.currentSrc||e.src||null,role:roleOf(e),name:e.getAttribute('aria-label')||e.labels?.[0]?.innerText||e.getAttribute('placeholder')||e.innerText||'',state:{disabled:!!e.disabled,checked:typeof e.checked==='boolean'?e.checked:null,selected:!!e.selected,expanded:e.getAttribute('aria-expanded')}};
 return {data:Object.fromEntries(fields.map(k=>[k,all[k]]))};
})`
