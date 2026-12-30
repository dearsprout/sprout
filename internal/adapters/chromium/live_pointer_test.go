package chromium

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

func TestChromiumLivePointerTimingOwnershipAndRelease(t *testing.T) {
	chrome := os.Getenv("SPROUT_TEST_CHROMIUM")
	if chrome == "" {
		t.Skip("requires isolated Chromium")
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<!doctype html><title>Human drag</title>
<body style="margin:0"><div id="box" style="position:absolute;left:20px;top:20px;width:100px;height:100px;background:red;touch-action:none"></div>
<input id="field" style="position:absolute;left:30px;top:180px;width:200px;height:30px;box-sizing:border-box">
<input type="password" style="position:absolute;left:30px;top:240px;width:200px;height:30px">
<div id="animation" style="position:absolute;top:300px;width:100px;height:30px;background:blue"></div>
<script>
let events=[]; for(const kind of ['pointerdown','pointermove','pointerup']) document.addEventListener(kind,e=>{
events.push({kind,x:e.clientX,y:e.clientY,buttons:e.buttons,time:performance.now()});
document.body.dataset.events=JSON.stringify(events);
if(e.buttons===1) box.style.left=(e.clientX-20)+'px';
});
function animate(t){animation.style.left=(Math.sin(t/100)*50+100)+'px';requestAnimationFrame(animate)} requestAnimationFrame(animate);
</script>`)
	}))
	defer site.Close()
	launcher := New(Config{Executable: chrome})
	launcher.testHosts = map[string]string{"live-pointer.test:80": strings.TrimPrefix(site.URL, "http://")}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	opened, err := launcher.Launch(ctx)
	liveCheck(t, err)
	e := opened.(*engine)
	defer e.Close()
	_, err = e.Navigate(ctx, "http://live-pointer.test/")
	liveCheck(t, err)
	frames := make(chan b.LiveFrame, 1)
	var count atomic.Int64
	streamCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- e.StreamFrames(streamCtx, func(f b.LiveFrame) {
			count.Add(1)
			if f.Anchor != "" {
				select {
				case frames <- f:
				default:
				}
			}
		})
	}()
	defer func() { stop(); <-done }()
	var frame b.LiveFrame
	select {
	case frame = <-frames:
	case <-ctx.Done():
		t.Fatal("no frame")
	}
	apply := func(kind, owner, gesture string, x, y int, want error) {
		t.Helper()
		_, err := e.ApplyLiveInput(ctx, frame, b.LiveInput{Kind: kind, OwnerID: owner, GestureID: gesture, X: x, Y: y})
		if !errors.Is(err, want) {
			t.Fatalf("%s: %v, want %v", kind, err, want)
		}
	}
	read := func(script string, out any) {
		t.Helper()
		f, err := e.topFrame(ctx)
		liveCheck(t, err)
		liveCheck(t, e.evaluateLiveDocument(ctx, f, script, out))
	}
	apply("pointer_down", "one", "a", 50, 250, b.ErrBlocked)
	apply("pointer_down", "one", "a", 40, 40, nil)
	liveCheck(t, pause(ctx, 100*time.Millisecond))
	apply("pointer_move", "one", "a", 70, 45, nil)
	var left string
	read(`document.querySelector('#box').style.left`, &left)
	if left != "50px" {
		t.Fatalf("move not visible before up: %s", left)
	}
	apply("pointer_move", "other", "a", 90, 45, b.ErrStale)
	liveCheck(t, e.ReleaseLivePointer(ctx, "other")) // Another connection cannot release this drag.
	liveCheck(t, pause(ctx, 130*time.Millisecond))
	apply("pointer_move", "one", "a", 110, 50, nil)
	apply("pointer_up", "one", "a", 110, 50, nil)
	var raw string
	read(`document.body.dataset.events`, &raw)
	var events []struct {
		Kind          string
		X, Y, Buttons int
		Time          float64
	}
	liveCheck(t, json.Unmarshal([]byte(raw), &events))
	if len(events) != 4 || events[0].Kind != "pointerdown" || events[1].X != 70 || events[2].X != 110 || events[3].Kind != "pointerup" || events[3].Buttons != 0 || events[2].Time-events[0].Time < 200 {
		t.Fatalf("human trajectory/timing changed: %s", raw)
	}
	// Explicit connection cleanup releases the held button at its last point.
	apply("pointer_down", "one", "b", 110, 50, nil)
	liveCheck(t, e.ReleaseLivePointer(ctx, "one"))
	read(`document.body.dataset.events`, &raw)
	liveCheck(t, json.Unmarshal([]byte(raw), &events))
	if events[len(events)-1].Kind != "pointerup" {
		t.Fatal("cleanup did not release")
	}
	// Engine watchdog is independent of the transport heartbeat and frames.
	apply("pointer_down", "one", "c", 110, 50, nil)
	at, before := time.Now(), count.Load()
	liveCheck(t, pause(ctx, 5300*time.Millisecond))
	read(`document.body.dataset.events`, &raw)
	liveCheck(t, json.Unmarshal([]byte(raw), &events))
	if events[len(events)-1].Kind != "pointerup" {
		t.Fatal("idle pointer remained held")
	}
	t.Logf("animated screencast %.1f fps over %s", float64(count.Load()-before)/time.Since(at).Seconds(), time.Since(at))
	// Script-driven focus changes and geometry are discoverable without a click.
	var ok bool
	read(`(()=>{document.querySelector('#field').focus();return true})()`, &ok)
	view, err := e.InspectLiveFocus(ctx, frame, "")
	liveCheck(t, err)
	if view.Focus == nil || view.Focus.Bounds == nil || *view.Focus.Bounds != (b.PixelRect{X: 30, Y: 180, Width: 200, Height: 30}) {
		t.Fatalf("focus bounds: %+v", view.Focus)
	}
	id := view.Focus.ID
	read(`(()=>{document.querySelector('#field').style.top='200px';return true})()`, &ok)
	view, err = e.InspectLiveFocus(ctx, frame, id)
	liveCheck(t, err)
	if view.Focus == nil || view.Focus.ID != id || view.Focus.Bounds.Y != 200 {
		t.Fatalf("focus motion: %+v", view.Focus)
	}
	read(`(()=>{document.querySelector('[type=password]').focus();return true})()`, &ok)
	view, err = e.InspectLiveFocus(ctx, frame, id)
	liveCheck(t, err)
	if view.Focus != nil {
		t.Fatal("sensitive input became editable")
	}
	apply("pointer_down", "one", "navigation", 110, 50, nil)
	_, err = e.Navigate(ctx, "http://live-pointer.test/next")
	liveCheck(t, err)
	apply("pointer_move", "one", "navigation", 120, 50, b.ErrStale)
}
