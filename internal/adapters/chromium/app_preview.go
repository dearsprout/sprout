package chromium

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	"image/png"
	"log/slog"
	"strings"
	"time"

	"golang.org/x/image/draw"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

// RenderAppPreview uses a fresh, offline profile, never a conversation window.
// An opaque sandboxed frame runs the published page. Its only host capability is
// querying a captured state snapshot; navigation, writes and tasks are unavailable.
func (l *Launcher) RenderAppPreview(ctx context.Context, source appsdata.PreviewSource, variant appsdata.PreviewVariant) ([]byte, error) {
	if !variant.Valid() {
		return nil, record.ErrInvalid
	}
	view := appView{width: appsdata.PreviewWidth, height: appsdata.PreviewHeight}
	if variant.Layout == "phone" {
		view = appView{width: appsdata.PhoneWidth, height: appsdata.PhoneHeight, phoneCard: true}
	}
	frame, err := l.renderApp(ctx, source, variant.Theme, view)
	if err != nil {
		return nil, err
	}
	return frame.PNG, nil
}

//go:embed app_audit.js
var auditChild string

func (l *Launcher) RenderAppAudit(ctx context.Context, source appsdata.PreviewSource, sample *appsdata.AuditSample) ([]appsdata.Frame, error) {
	phone := appView{width: appsdata.PhoneWidth, height: appsdata.PhoneHeight, audit: true}
	views := []appView{phone, {width: 1280, height: 800, audit: true}}
	if sample != nil {
		phone.sample = sample
		views = append(views, phone)
	}
	var frames []appsdata.Frame
	for _, view := range views {
		for _, theme := range []string{"light", "dark"} {
			deadline, cancel := context.WithTimeout(ctx, 20*time.Second)
			f, err := l.renderApp(deadline, source, theme, view)
			cancel()
			if err != nil {
				return nil, fmt.Errorf("%s %d×%d %s: %w", f.State, f.Width, f.Height, theme, err)
			}
			frames = append(frames, f)
		}
	}
	return frames, nil
}

type appView struct {
	width, height    int
	audit, phoneCard bool
	sample           *appsdata.AuditSample
}

const phoneTop = 47 + 44
const phoneBottom = 34

func phoneTouch() map[string]any { return map[string]any{"enabled": true, "maxTouchPoints": 5} }

func appMetrics(width, height int) map[string]any {
	phone := width == appsdata.PhoneWidth
	scale := 1
	if phone {
		scale = appsdata.PhoneScale
	}
	return map[string]any{"width": width, "height": height, "deviceScaleFactor": scale, "mobile": phone}
}

func (l *Launcher) renderApp(ctx context.Context, source appsdata.PreviewSource, theme string, view appView) (appsdata.Frame, error) {
	width, height, audit := view.width, view.height, view.audit
	scale := 1
	phone := width == appsdata.PhoneWidth
	if phone {
		scale = appsdata.PhoneScale
	}
	frame := appsdata.Frame{Width: width, Height: height, Theme: theme, Errors: []string{}, Small: []string{}, Contrast: []string{}, Obscured: []string{}}
	frame.State = "initial"
	var sampleScript string
	if view.sample != nil {
		frame.State = "sample"
		source.Query = view.sample.Query
		sampleScript = view.sample.Script
	}
	scope := newProxyScope()
	scope.close()
	e, err := l.launchAtScale(ctx, scope, scale)
	if err != nil {
		return frame, err
	}
	defer e.Close()
	if err := e.pageCommand(ctx, "Emulation.setDeviceMetricsOverride", appMetrics(width, height), nil); err != nil {
		return frame, err
	}
	if phone {
		e.documents.mu.Lock()
		e.documents.phonePreview = true
		e.documents.mu.Unlock()
		if err := e.pageCommand(ctx, "Target.setAutoAttach", attachIframes(true), nil); err != nil {
			return frame, err
		}
		if err := e.pageCommand(ctx, "Emulation.setTouchEmulationEnabled", phoneTouch(), nil); err != nil {
			return frame, err
		}
	}
	if err := e.pageCommand(ctx, "Emulation.setEmulatedMedia", map[string]any{"features": []map[string]string{{"name": "prefers-color-scheme", "value": theme}, {"name": "prefers-reduced-motion", "value": "reduce"}}}, nil); err != nil {
		return frame, err
	}
	// Both supported published formats require a literal <head>. Prepending the
	// host bridge here ensures page scripts see it before their first query.
	if !strings.Contains(source.HTML, "<head>") {
		return frame, errors.New("preview page has no head")
	}
	policy := `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; connect-src 'none'; base-uri 'none'; form-action 'none'">`
	// A desktop scrollbar would consume 15 CSS pixels in a long phone page
	// and change line wrapping when we expand the sample to its full height.
	if phone {
		policy += `<style>*{scrollbar-width:none!important}</style>`
	}
	nonce := ""
	if source.Dynamic || source.Query != nil {
		nonce = record.NewID()
	}
	extra, host := "", previewHost
	top, bottom := 0, 0
	if audit || view.phoneCard {
		top = 56
		if phone {
			top, bottom = phoneTop, phoneBottom
		}
		// An opaque child receives only the same message as an embedded device
		// page. Keep simulated chrome outside it, away from DOM diagnostics.
		host += fmt.Sprintf(`
        const insets={type:'sprout.app.insets',top:%d,bottom:%d,pageNonce:%q};
        addEventListener('message',e=>{
          if(e.source===document.querySelector('iframe')?.contentWindow && e.data?.type==='ready')e.source.postMessage(insets,'*');
        });`, top, bottom, nonce)
		if audit {
			extra = ";" + auditChild
		}
		if view.sample != nil {
			extra += sampleChild
			host += sampleHost
		}
		if nonce != "" {
			policy += fmt.Sprintf(`<style>:root{--sprout-safe-top:%dpx;--sprout-safe-bottom:%dpx}html{box-sizing:border-box;padding-top:var(--sprout-safe-top)!important;padding-bottom:var(--sprout-safe-bottom)!important}</style>`, top, bottom)
		}
	}
	script := `<script data-accent="` + html.EscapeString(source.Accent) + `" data-sprout-app-nonce="` + nonce + `">` + strings.ReplaceAll(previewChild, "__PREVIEW_THEME__", theme) + appsdata.AppTheme + extra + `</script>`
	child := strings.Replace(source.HTML, "<head>", "<head>"+policy+appsdata.StyleTag()+script, 1)
	document := `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><style>html,body,iframe{margin:0;border:0;width:100%;height:100%;overflow:hidden}</style><script>` + host + `</script></head><body>` +
		`<iframe sandbox="allow-scripts" referrerpolicy="no-referrer" srcdoc="` + html.EscapeString(child) + `"></iframe></body></html>`
	// Give the root a committed document before its opaque child is attached.
	// setDocumentContent on the initial about:blank crashes site-isolated Chrome
	// versions when they create the sandboxed child (SiteInstance has_site_).
	var navigation struct {
		ErrorText string `json:"errorText"`
	}
	if err := e.pageCommand(ctx, "Page.navigate", map[string]string{"url": "data:text/html;charset=utf-8;base64," + base64.StdEncoding.EncodeToString([]byte(document))}, &navigation); err != nil {
		return frame, err
	}
	if navigation.ErrorText != "" {
		return frame, errors.New("app preview navigation failed")
	}

	// Keep time for capture, profile cleanup and persistence even if the page
	// never fires load, delays fonts indefinitely or stays empty.
	wait := 6 * time.Second
	if view.sample != nil {
		wait *= 2
	}
	if deadline, ok := ctx.Deadline(); ok {
		wait = min(wait, time.Until(deadline)-2*time.Second)
	}
	// Capture with the outer deadline so an expiring poll cannot break the
	// CDP pipe. Reuse the first nonblank capture, including canvas pixels.
	capture := func() error {
		data, _, err := e.captureViewport(ctx, width*scale, frame.Height*scale)
		if err != nil {
			return err
		}
		if view.phoneCard {
			frame.PNG, frame.Blank, err = phoneCardPreview(data)
		} else {
			if phone {
				data, err = scaleAudit(data, width, frame.Height)
				if err != nil {
					return err
				}
			}
			frame.PNG = data
			frame.Blank = blankPreview(data)
		}
		return err
	}
	settleCtx, cancel := context.WithTimeout(ctx, wait)
	state, err := e.settlePreview(settleCtx, source, &frame, sampleScript, capture)
	cancel()
	defer state.logIssues(ctx, &frame)
	if err != nil {
		return frame, err
	}
	if !audit && !frame.Settled {
		return frame, errors.New(frame.SettleError)
	}
	if len(frame.PNG) == 0 {
		empty := frame.Blank
		if err := capture(); err != nil {
			return frame, err
		}
		frame.Blank = empty || frame.Blank
	}
	if !audit && frame.Blank {
		return frame, errors.New("首屏没有可见内容")
	}
	if audit {
		inspectCtx, finish := context.WithTimeout(ctx, time.Second)
		err := e.diagnose(inspectCtx, &frame, &state)
		finish()
		if err != nil {
			// A failed diagnostic channel is not a page script exception.
			state.diagnosisFailed = true
			return frame, fmt.Errorf("未收到页面诊断: %w", err)
		}
		if frame.TailEvidence {
			frame.TailEvidence = false
			tail, _, err := e.captureViewport(ctx, width*scale, frame.Height*scale)
			if err == nil {
				if joined, ok := withTail(frame.PNG, tail, scale); ok {
					frame.PNG = joined
					frame.TailEvidence = true
				}
			}
		}
	}

	return frame, nil
}

// Keep the initial viewport and append the last 220 CSS pixels only
// when hit testing suggests that a floating element covers the tail.
func withTail(first, tail []byte, scale int) ([]byte, bool) {
	a, err := png.Decode(bytes.NewReader(first))
	if err != nil {
		return nil, false
	}
	b, err := png.Decode(bytes.NewReader(tail))
	if err != nil {
		return nil, false
	}
	w, h := a.Bounds().Dx(), a.Bounds().Dy()
	const strip = 220
	if h < strip || b.Bounds() != image.Rect(0, 0, w*scale, h*scale) {
		return nil, false
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h+8+strip))
	draw.Draw(dst, a.Bounds(), a, image.Point{}, draw.Src)
	draw.Draw(dst, image.Rect(0, h, w, h+8), image.Black, image.Point{}, draw.Src)
	draw.BiLinear.Scale(dst, image.Rect(0, h+8, w, h+8+strip), b, image.Rect(0, (h-strip)*scale, w*scale, h*scale), draw.Src, nil)
	var out bytes.Buffer
	err = png.Encode(&out, dst)
	return out.Bytes(), err == nil
}

func scaleAudit(data []byte, width, height int) ([]byte, error) {
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	// At 2x, average each 2×2 block without bleeding sharp edges into adjacent rows.
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	var out bytes.Buffer
	err = png.Encode(&out, dst)
	return out.Bytes(), err
}

// Choose the crop on the same paint that settles the preview. A blank top
// strip alone must not keep a vertically centered page polling.
func phoneCardPreview(data []byte) ([]byte, bool, error) {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, false, err
	}
	screen, ok := img.(interface {
		image.RGBA64Image
		SubImage(image.Rectangle) image.Image
	})
	const scale = appsdata.PhoneScale
	if !ok || screen.Bounds() != image.Rect(0, 0, appsdata.PhoneWidth*scale, appsdata.PhoneHeight*scale) {
		return nil, false, errors.New("invalid phone preview viewport")
	}
	visible := screen.Bounds()
	visible.Min.Y += phoneTop * scale
	visible.Max.Y -= phoneBottom * scale
	crop := phoneCardCrop(screen.SubImage(visible).(image.RGBA64Image))
	if crop.Empty() {
		return data, true, nil
	}
	var card bytes.Buffer
	err = png.Encode(&card, screen.SubImage(crop))
	return card.Bytes(), false, err
}

func phoneCardCrop(screen image.RGBA64Image) image.Rectangle {
	const height = appsdata.PhoneCardHeight * appsdata.PhoneScale
	bounds := screen.Bounds()
	background := screen.RGBA64At(0, bounds.Min.Y)
	flat := func(y int) bool {
		for x := range bounds.Dx() {
			if screen.RGBA64At(x, y+bounds.Min.Y) != background {
				return false
			}
		}
		return true
	}
	first, end := 0, bounds.Dy()
	for first < end && flat(first) {
		first++
	}
	if first == end {
		return image.Rectangle{}
	}
	y := 0
	if first >= height {
		for flat(end - 1) {
			end--
		}
		y = first - 16*appsdata.PhoneScale
		if end-first <= height {
			y = first - (height-(end-first))/2
		}
		y = min(y, bounds.Dy()-height)
	}
	return image.Rect(0, y, bounds.Dx(), y+height).Add(bounds.Min)
}

// A flat color is empty regardless of hue.
func blankPreview(data []byte) bool {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return true
	}
	bounds := img.Bounds()
	first := img.At(bounds.Min.X, bounds.Min.Y)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if img.At(x, y) != first {
				return false
			}
		}
	}
	return true
}

type previewCall struct {
	ID   int             `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

type previewStatus struct {
	Loaded, Ready, FirstWindow          bool
	Visible, Changing                   bool
	Paint                               string
	Pending, Errors, Rejections, Denied int
	Calls                               []previewCall
	unanswered, queryErrors             int
	diagnosisFailed                     bool
}

func (s previewStatus) settleError() string {
	var reasons []string
	switch {
	case !s.Loaded:
		reasons = append(reasons, "页面 load 未完成")
	case !s.Ready || s.Paint == "fonts":
		reasons = append(reasons, "字体未加载完成")
	case s.FirstWindow:
		reasons = append(reasons, "首轮查询等待窗口未结束")
	}
	if s.unanswered > 0 {
		reasons = append(reasons, fmt.Sprintf("%d 个查询未返回", s.unanswered))
	}
	if n := s.Pending - s.unanswered; n > 0 {
		reasons = append(reasons, fmt.Sprintf("页面未确认接收 %d 个查询结果", n))
	}
	if len(reasons) == 0 {
		return "首屏绘制未完成"
	}
	return strings.Join(reasons, "，")
}

func (s *previewStatus) logIssues(ctx context.Context, f *appsdata.Frame) {
	if f.ContentChanging {
		slog.InfoContext(ctx, "app preview captured during animation", "state", f.State, "width", f.Width, "height", f.Height, "theme", f.Theme, "content_changing", true)
	}
	reasons := f.RenderIssues()
	if s.Errors > 0 {
		reasons = append(reasons, "脚本异常")
	}
	if s.Rejections > 0 {
		reasons = append(reasons, "未处理的 Promise 拒绝")
	}
	if s.Denied > 0 {
		reasons = append(reasons, "只读桥拒绝写入")
	}
	if s.queryErrors > 0 {
		reasons = append(reasons, "查询失败")
	}
	if s.diagnosisFailed {
		reasons = append(reasons, "未收到页面诊断")
	}
	if len(reasons) > 0 {
		slog.WarnContext(ctx, "app preview capturing with page issues",
			"state", f.State, "width", f.Width, "height", f.Height, "theme", f.Theme,
			"reasons", strings.Join(reasons, "，"), "settled", f.Settled,
			"script_errors", s.Errors, "unhandled_rejections", s.Rejections,
			"read_only_denials", s.Denied, "query_errors", s.queryErrors)
	}
}

func (e *engine) settlePreview(ctx context.Context, source appsdata.PreviewSource, frame *appsdata.Frame, sampleScript string, capture func() error) (state previewStatus, captureErr error) {
	queries := 0
	measure := frame.State == "sample"
	// Dynamic pages may start their first read from a deferred load handler.
	// A reply only counts as delivered once the child has consumed it.
	poll := fmt.Sprintf(`typeof preview==='undefined'?{}:pollPreview(%t)`, source.Dynamic || source.Query != nil)

	defer func() {
		if state.Denied > 0 {
			frame.Errors = append(frame.Errors, "read-only bridge denied write")
		}
		frame.ContentChanging = state.Changing
		if !frame.Settled && frame.SettleError == "" && captureErr == nil {
			frame.SettleError = state.settleError()
		}
	}()
	for ctx.Err() == nil {
		if err := e.previewEvaluate(ctx, poll, &state); err != nil {
			if !errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
				return state, fmt.Errorf("无法读取页面加载状态: %w", err)
			}
			return
		}
		state.unanswered = len(state.Calls)
		if state.Pending > 0 || state.Paint == "fonts" {
			frame.Settled = false
		}
		for _, call := range state.Calls {
			queries++
			var reply struct {
				ID       int             `json:"id"`
				Result   json.RawMessage `json:"result,omitempty"`
				Rejected bool            `json:"rejected,omitempty"`
			}
			reply.ID = call.ID
			var queryErr error
			if queries <= 32 && source.Query != nil && len(call.Args) <= 64<<10 {
				result, err := source.Query(ctx, call.Name, call.Args)
				queryErr = err
				if err == nil && len(result) <= 2<<20 && json.Valid(result) {
					reply.Result = result
				}
			}
			if reply.Result == nil {
				state.queryErrors++
				message := "query failed: " + call.Name
				if frame.State == "sample" && queryErr != nil {
					message += fmt.Sprintf(": %.256s", queryErr.Error())
				}
				frame.Errors = append(frame.Errors, message)
				reply.Rejected = true
			}
			message, _ := json.Marshal(reply)
			if err := e.previewEvaluate(ctx, `document.querySelector('iframe').contentWindow.postMessage(`+string(message)+`,'*');true`, nil); err != nil {
				return
			}
			state.unanswered--
		}
		if state.Paint == "done" {
			// Preserve the same child, query budget and diagnostics throughout.
			if sampleScript != "" {
				if _, err := e.samplePage(ctx, sampleScript); err != nil {
					frame.SettleError = "样例脚本执行未完成"
					frame.Errors = append(frame.Errors, "sample_script: "+err.Error())
					return
				}
				sampleScript = ""
				continue
			}
			if measure {
				measure = false
				height, err := e.samplePage(ctx, "")
				if err != nil {
					frame.SettleError = "无法测量样例页"
					frame.Errors = append(frame.Errors, err.Error())
					return
				}
				if height > frame.Height {
					frame.Height = min(height, 2400)
					if err := e.pageCommand(ctx, "Emulation.setDeviceMetricsOverride", appMetrics(frame.Width, frame.Height), nil); err != nil {
						frame.SettleError = "无法展开样例页"
						frame.Errors = append(frame.Errors, err.Error())
						return
					}
				}
				// Measurement scrolls to the top even when no resize is needed.
				// Wait for the new revision before accepting its screenshot.
				continue
			}
			frame.Settled = true
			frame.Blank = !state.Visible
			if state.Visible {
				if captureErr = capture(); captureErr != nil || !frame.Blank {
					return
				}
			}
			// Text, images and canvas pixels can arrive without another DOM
			// mutation. Keep polling in the original time budget.
			if pause(ctx, 100*time.Millisecond) != nil {
				return
			}
			continue
		}
		if pause(ctx, 40*time.Millisecond) != nil {
			return
		}
	}
	return
}

func (e *engine) diagnose(ctx context.Context, f *appsdata.Frame, status *previewStatus) error {
	if err := e.previewEvaluate(ctx, `document.querySelector('iframe').contentWindow.postMessage({inspect:true},'*');true`, nil); err != nil {
		return err
	}
	for {
		var state struct {
			Diagnostics *struct {
				Small, Contrast, Obscured []string
				Overflow                  int
				TailCovered               bool
			}
			Issues             []string
			Errors, Rejections int
		}
		if err := e.previewEvaluate(ctx, `({diagnostics:preview.diagnostics,issues:preview.issues,errors:preview.errors,rejections:preview.rejections})`, &state); err != nil {
			return err
		}
		if d := state.Diagnostics; d != nil {
			status.Errors, status.Rejections = state.Errors, state.Rejections
			f.TailEvidence = d.TailCovered
			f.Obscured = d.Obscured
			f.Small = d.Small
			f.Contrast = d.Contrast
			f.Overflow = d.Overflow
			f.Errors = append(f.Errors, state.Issues...)
			return nil
		}
		if err := pause(ctx, 20*time.Millisecond); err != nil {
			return err
		}
	}
}

func (e *engine) previewEvaluate(ctx context.Context, expression string, target any) error {
	// A CDP write interrupted by the polling deadline closes the entire pipe.
	// Stop polling a little early so the capture command can still use it.
	if end, ok := ctx.Deadline(); ok && time.Until(end) < 100*time.Millisecond {
		return context.DeadlineExceeded
	}
	var out struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception json.RawMessage `json:"exceptionDetails"`
	}
	err := e.pageCommand(ctx, "Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true}, &out)
	if err != nil {
		return err
	}
	if len(out.Exception) > 0 {
		return errors.New("preview bridge evaluation failed")
	}
	if target != nil {
		return json.Unmarshal(out.Result.Value, target)
	}
	return nil
}

const previewHost = `const preview={loaded:false,ready:false,readyAt:0,queried:false,pending:0,errors:0,rejections:0,denied:0,
 changed:performance.now(),eligibleAt:0,changing:false,visible:false,revision:0,paint:'',calls:[],issues:[]};
function previewChanged(kind) {
 const previous=preview.changed;
 preview.changed=performance.now();
 if(kind==='content'){
   // A late mutation can invalidate a quiet paint, but only until the cap.
   if(preview.eligibleAt && preview.changed-preview.eligibleAt>=1000){
     if(preview.changed-previous<250)preview.changing=true;
     return;
   }
 }else preview.eligibleAt=0;
 preview.revision++;
 preview.paint='';
}
function pollPreview(dynamic) {
 const now=performance.now(),quiet=now-preview.changed>250;
 const firstWindow=dynamic&&!preview.queried&&now-preview.readyAt<1200;
 if(preview.loaded&&preview.ready&&!firstWindow&&!preview.pending){
   preview.eligibleAt ||= now;
   if(!preview.paint && (quiet || now-preview.eligibleAt>=1000)){
     if(!quiet)preview.changing=true;
     preview.paint='waiting';
     document.querySelector('iframe').contentWindow.postMessage({type:'paint',revision:++preview.revision},'*');
   }
 }
 const state={...preview,firstWindow,calls:preview.calls.splice(0)};
 if(preview.paint==='done')preview.paint='';
 return state;
}
window.addEventListener('message',e=>{
 if(e.source!==document.querySelector('iframe')?.contentWindow)return;
 const m=e.data;if(!m||typeof m!=='object')return;
 switch(m.type){
  case 'diagnostics':preview.diagnostics=m;return;
  case 'error':case 'rejection':
   const reason=m.type==='error'?'脚本异常':'未处理的 Promise 拒绝';
   if(preview.issues.length<24)preview.issues.push(reason+' '+String(m.message||m.type).slice(0,512));
   if(m.type==='error')preview.errors++;else preview.rejections++;return;

  case 'denied':preview.denied++;return;
  case 'loaded':preview.loaded=true;break;
  case 'ready':preview.ready=true;preview.readyAt=performance.now();break;
  case 'content':break;
  case 'paint':
   if(preview.paint&&m.revision===preview.revision){
     preview.paint=m.phase;
     preview.visible=m.visible===true;
     if(m.changing===true)preview.changing=true;
   }
   return;
  case 'query':
   if(preview.calls.length<32&&Number.isSafeInteger(m.id)&&typeof m.name==='string'){
    preview.calls.push(m);preview.pending++;preview.queried=true;
   }
   break;
  case 'delivered':if(preview.pending>0)preview.pending--;break;
  default:return;
 }
 previewChanged(m.type);
});`

const previewChild = `(()=>{
 window.addEventListener('error',e=>parent.postMessage({type:'error',message:e.message+' @ '+e.lineno+':'+e.colno},'*'));
 window.addEventListener('unhandledrejection',e=>parent.postMessage({type:'rejection',message:String(e.reason)},'*'));
 document.documentElement.dataset.theme='__PREVIEW_THEME__';
 document.documentElement.style.colorScheme='__PREVIEW_THEME__';
 let seq=0;const pending=new Map();
 const failure=code=>Object.assign(new Error(code),{name:'AppError',code});
 const deny=()=>{parent.postMessage({type:'denied'},'*');return Promise.reject(failure('preview_read_only'));};
 Object.defineProperty(window,'sproutApp',{value:Object.freeze({
  version:1,
  query:(name,args={})=>new Promise((resolve,reject)=>{
   const id=seq+1;
   try{
    if(seq>=32||pending.size>=16||typeof name!=='string'||JSON.stringify(args).length>65536){reject(failure('preview_query_limit'));return;}
    parent.postMessage({type:'query',id,name,args},'*');
    seq=id;pending.set(id,{resolve,reject});
   }catch{reject(failure('invalid_request'));}
  }),action:deny,task:deny,newActionId:()=>Array.from(crypto.getRandomValues(new Uint8Array(16)),b=>b.toString(16).padStart(2,'0')).join(''),subscribe:()=>()=>{}
 })});
 window.addEventListener('message',async e=>{
  if(e.source!==parent)return;
  const m=e.data;
  if(m?.type==='paint'){
   // Wait for a paint opportunity in the child, including fonts introduced
   // by query results or sample data. The parent fences query revisions.
   const report=(phase,visible,changing)=>parent.postMessage({type:'paint',revision:m.revision,phase,visible,changing},'*');
   await new Promise(requestAnimationFrame);
   report('fonts');
   await document.fonts.ready;
   report('drawing');
   const before=canvasSamples();
   await new Promise(requestAnimationFrame);
   const after=canvasSamples();
   const changing=after.some((pixels,i)=>pixels?.some((value,j)=>value!==before[i]?.[j]));
   report('done',hasVisibleContent(after),changing || document.getAnimations().some(a=>a.playState==='running') ||
          (styleChanging && performance.now()-lastStyle<120));
   return;
  }
  const p=pending.get(m?.id);if(!p)return;
  pending.delete(m.id);
  if(m.rejected)p.reject(failure('preview_query_failed'));else p.resolve(m.result);
  requestAnimationFrame(()=>parent.postMessage({type:'delivered',id:m.id},'*'));
 });
 // Attribute animations never delay a paint.
 let lastStyle=0,styleChanging=false;
 new MutationObserver(records=>{
  if(records.some(r=>r.type!=='attributes'))parent.postMessage({type:'content'},'*');
  if(records.some(r=>r.type==='attributes'&&(r.target instanceof SVGElement||r.attributeName==='style'||r.attributeName==='class'))){
   const now=performance.now();
   styleChanging=lastStyle>0 && now-lastStyle<100;
   lastStyle=now;
  }
 }).observe(document.documentElement,{subtree:true,childList:true,characterData:true,attributes:true});
 const inside=r=>r.width>0&&r.height>0&&r.right>0&&r.bottom>0&&r.left<innerWidth&&r.top<innerHeight;
 const visible=el=>el.checkVisibility({opacityProperty:true,visibilityProperty:true,contentVisibilityAuto:true});
 // Read a small copy, never acquire or replace a page's rendering context.
 // The final screenshot checks the actual composited pixels at full size.
 function canvasSamples(){
  const samples=[];
  for(const el of document.querySelectorAll('canvas')){
   if(!visible(el)||!inside(el.getBoundingClientRect())||!el.width||!el.height)continue;
   const copy=document.createElement('canvas');
   copy.width=Math.min(128,el.width);copy.height=Math.min(128,el.height);
   const ctx=copy.getContext('2d',{willReadFrequently:true});
   try{
    ctx.drawImage(el,0,0,copy.width,copy.height);
    samples.push(ctx.getImageData(0,0,copy.width,copy.height).data);
   }catch{
    // Unreadable canvases still get the screenshot pixel check.
    samples.push(null);
   }
  }
  return samples;
 }
 function hasVisibleContent(samples){
  if(samples.some(pixels=>pixels===null||pixels.some((v,i)=>i%4===3&&v)))return true;
  const painted=color=>color!=='transparent'&&!/^(?:rgba\(.*,|.*\/)\s*0\)$/.test(color);
  const range=document.createRange();
  for(const el of [document.body,...document.body.querySelectorAll('*')]){
   if(!visible(el))continue;
   if(el!==document.body&&!inside(el.getBoundingClientRect()))continue;
   const s=getComputedStyle(el);
   if(painted(s.color)){
    for(const n of el.childNodes){
     if(n.nodeType!==3||!n.nodeValue.trim())continue;
     range.selectNodeContents(n);
     if([...range.getClientRects()].some(inside))return true;
    }
   }
   if(el===document.body)continue;
   if(el.matches('svg,video')||el.matches('img')&&el.naturalWidth>0)return true;
   if(s.backgroundImage!=='none'||painted(s.backgroundColor))return true;
   if(['Top','Right','Bottom','Left'].some(edge=>parseFloat(s['border'+edge+'Width'])>0&&painted(s['border'+edge+'Color'])))return true;
  }
  return false;
 }
 window.addEventListener('load',async()=>{
  parent.postMessage({type:'loaded'},'*');
  await document.fonts.ready;
  parent.postMessage({type:'ready'},'*');
 },{once:true});
})();`
