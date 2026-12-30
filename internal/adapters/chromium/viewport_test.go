package chromium

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/dearsprout/sprout/internal/adapters/exec/snapshots"
	sqlitepkg "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func viewportLauncher(t *testing.T) *Launcher {
	t.Helper()
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM to test against an installed browser")
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.Host == "child.test" {
			fmt.Fprint(w, `<!doctype html><body style="background:red;margin:0">
			<div style="background:blue;width:30px;height:30px"></div>
			<div style="position:fixed;bottom:0;right:0;background:magenta;width:30px;height:30px"></div>`)
			return
		}
		fmt.Fprint(w, `<!doctype html><title>0</title><style>
		body{margin:0;height:3800px;background:#008000}
		button{box-sizing:border-box;width:80px;height:40px;border:none;background:#00f;color:white}
		#sticky{position:sticky;display:block;top:20px;margin-left:220px}
		iframe{position:fixed;left:20px;top:90px;width:200px;height:100px;border:none}
		#target{position:absolute;top:550px;right:25px}
		a{position:fixed;top:240px;left:30px}
		</style>
		<button id="sticky" onclick="document.title=String(+document.title+1)">Sticky</button>
		<iframe src="http://child.test/"></iframe>
		<button id="target" onclick="document.title=String(+document.title+10)">Target</button>
		<a target="_blank" href="/popup">Popup</a>`)
	}))
	t.Cleanup(site.Close)
	l := New(Config{Executable: executable})
	local := strings.TrimPrefix(site.URL, "http://")
	l.testHosts = map[string]string{"parent.test:80": local, "child.test:80": local}
	return l
}

func checkViewportImage(t *testing.T, img image.Image, width, height, scale int) {
	t.Helper()
	if bounds := img.Bounds(); bounds.Dx() != width*scale || bounds.Dy() != height*scale {
		t.Fatalf("image %v for %dx%d @%d", bounds, width, height, scale)
	}
	// Check both corners of the isolated child. A mismatched compositor
	// leaves the lower right corner painted with the parent background.
	r, g, b, _ := img.At(206*scale, 175*scale).RGBA()
	_, _, blue, _ := img.At(32*scale, 100*scale).RGBA()
	if r < 0xc000 || g > 0x4000 || b < 0xc000 || blue < 0xc000 {
		t.Fatalf("child clipped at %dx%d @%d (bottom right %d,%d,%d, top left blue %d)", width, height, scale, r, g, b, blue)
	}
}

func TestViewportStreamAndPreview(t *testing.T) {
	launcher := viewportLauncher(t)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	store, err := sqlitepkg.Open(ctx, filepath.Join(t.TempDir(), "browser.sqlite"), policies.New())
	liveCheck(t, err)
	defer store.Close()
	liveCheck(t, store.Migrate(ctx))
	files, err := snapshots.NewFileSnapshots(store, t.TempDir())
	liveCheck(t, err)
	defer files.Close()
	life, stop := context.WithCancel(ctx)
	manager := browser.New(life, store, launcher, browser.WithSnapshots(files))
	defer func() { stop(); manager.Wait() }()
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	liveCheck(t, err)
	const id = "viewport-test"
	opened, _, err := manager.OpenManual(ctx, session.ID, id)
	liveCheck(t, err)
	current, err := manager.Act(ctx, session.ID, id, b.User, b.Action{Kind: "navigate", URL: "http://parent.test/", Revision: opened.Run.Revision})
	liveCheck(t, err)
	api := httptest.NewServer(server.New(store, server.Config{Browser: manager}))
	defer api.Close()
	base := api.URL + "/api/v1/sessions/" + session.ID + "/browser-runs/" + id
	request := func(method, path, body string, status int) (http.Header, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, base+path, strings.NewReader(body))
		liveCheck(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", api.URL)
		resp, err := api.Client().Do(req)
		liveCheck(t, err)
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		liveCheck(t, err)
		if resp.StatusCode != status {
			t.Fatalf("%s %s: %d, want %d (%d bytes)", method, path, resp.StatusCode, status, len(data))
		}
		return resp.Header, data
	}
	ticket := func(mode, viewport string) string {
		t.Helper()
		_, data := request("POST", "/stream-tickets", `{"mode":"`+mode+`"`+viewport+`}`, 201)
		var issue struct{ Ticket string }
		liveCheck(t, json.Unmarshal(data, &issue))
		return issue.Ticket
	}
	preview := func(interactive bool, width, height, scale int) string {
		t.Helper()
		path := "/preview"
		if interactive {
			path += "?interactive=1"
		}
		h, data := request("GET", path, "", 200)
		img, err := png.Decode(bytes.NewReader(data))
		liveCheck(t, err)
		checkViewportImage(t, img, width, height, scale)
		frame := h.Get("X-Sprout-Frame-Id")
		if interactive != (frame != "") || interactive && (h.Get("X-Sprout-Frame-Width") != strconv.Itoa(width) || h.Get("X-Sprout-Frame-Height") != strconv.Itoa(height)) {
			t.Fatalf("preview headers %v", h)
		}
		return frame
	}
	for _, invalid := range []string{`null`, `{}`, `{"width":360}`, `{"height":720}`, `{"width":-1,"height":720}`, `{"width":360,"height":-1}`, `{"width":380.5,"height":640}`, `{"width":"360","height":720}`, `{"width":null,"height":720}`} {
		request("POST", "/stream-tickets", `{"mode":"observe","viewport":`+invalid+`}`, 400)
	}
	ticket("observe", "")
	old := preview(true, 960, 640, 1)
	ticket("observe", `,"viewport":{"width":0,"height":2000}`)
	_, stale := request("POST", "/actions", fmt.Sprintf(`{"kind":"pointer_click","revision":%d,"frameId":%q,"x":245,"y":32}`, current.Run.Revision, old), 409)
	if !bytes.Contains(stale, []byte("stale_reference")) {
		t.Fatalf("old preview: %s", stale)
	}
	preview(true, 320, 1200, 2)
	ticket("control", `,"viewport":{"width":3000,"height":1}`)
	preview(true, 1440, 320, 1)
	const phone = `,"viewport":{"width":393,"height":713}`
	ticket("observe", phone)
	ticket("control", "")
	preview(true, 393, 713, 2)
	connection, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/stream", &websocket.DialOptions{Subprotocols: []string{"sprout.browser.v1"}, HTTPHeader: http.Header{"Origin": {api.URL}}})
	liveCheck(t, err)
	defer connection.CloseNow()
	liveCheck(t, connection.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","ticket":"`+ticket("control", phone)+`"}`)))
	readLiveReady(t, ctx, connection, "control")
	read := func(width, height, scale int) liveHTTPHeader {
		t.Helper()
		for {
			header, img := readLiveHTTPFrame(t, ctx, connection)
			if header.Width == width && header.Height == height && header.Interactive {
				checkViewportImage(t, img, width, height, scale)
				return header
			}
		}
	}
	apply := func(frame liveHTTPHeader, action, args, want string) {
		t.Helper()
		input := fmt.Sprintf(`{"type":"input","actionId":%q,"frameId":%q,"tabId":%q,"revision":%d,%s}`, action, frame.ID, frame.Tab, frame.Revision, args)
		liveCheck(t, connection.Write(ctx, websocket.MessageText, []byte(input)))
		for {
			kind, payload, err := connection.Read(ctx)
			liveCheck(t, err)
			if kind == websocket.MessageBinary {
				continue
			}
			var ack struct{ Status, Code string }
			liveCheck(t, json.Unmarshal(payload, &ack))
			if (want == "" && ack.Status != "applied") || ack.Code != want {
				t.Fatalf("%s: %s", action, payload)
			}
			return
		}
	}
	first := read(393, 713, 2)
	preview(false, 393, 713, 2)
	ticket("observe", phone)
	const click = `"kind":"pointer_click","x":245,"y":32`
	apply(first, "same", click, "")
	beforeResize := read(393, 713, 2)
	for beforeResize.Revision == first.Revision {
		beforeResize = read(393, 713, 2)
	}
	ticket("observe", `,"viewport":{"width":1099,"height":805}`)
	check := read(1099, 805, 1)
	apply(beforeResize, "expired", click, "stale_reference")
	apply(check, "wide", click, "")
	ticket("observe", phone)
	read(393, 713, 2)
	run, err := manager.Get(ctx, session.ID, id)
	liveCheck(t, err)
	if run.Title != "2" {
		t.Fatalf("expected two clicks, got %q", run.Title)
	}
	_, err = manager.Act(ctx, session.ID, id, b.User, b.Action{Kind: "close", Revision: run.Revision})
	liveCheck(t, err)
	preview(false, 393, 713, 2)
	run, err = manager.Get(ctx, session.ID, id)
	liveCheck(t, err)
	if run.Status != b.Closed || !run.PreviewAvailable {
		t.Fatalf("missing terminal card: %+v", run)
	}
}

func TestViewportCoordinatesAndTabs(t *testing.T) {
	l := viewportLauncher(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	instance, err := l.Launch(ctx)
	liveCheck(t, err)
	e := instance.(*engine)
	defer e.Close()
	page, err := e.Navigate(ctx, "http://parent.test/")
	liveCheck(t, err)
	tabs, err := e.Tabs(ctx)
	liveCheck(t, err)
	original := tabs[0].ID
	checkSize := func(size b.Viewport) {
		t.Helper()
		var metrics []int
		liveCheck(t, e.evaluate(ctx, e.world, "[innerWidth,innerHeight,devicePixelRatio]", &metrics))
		if len(metrics) != 3 || metrics[0] != size.Width || metrics[1] != size.Height || metrics[2] != size.Scale() {
			t.Fatalf("got %v, want %+v", metrics, size)
		}
	}
	total := 0
	for _, size := range []b.Viewport{{Width: 1099, Height: 805}, {Width: 393, Height: 713}} {
		old := refNamed(t, page, "Sticky")
		liveCheck(t, e.ResizeViewport(ctx, size))
		page, err = e.Inspect(ctx)
		liveCheck(t, err)
		checkSize(size)
		if _, err := e.Click(ctx, old); !errors.Is(err, b.ErrStale) {
			t.Fatalf("old element %s: %v", old, err)
		}
		liveCheck(t, e.ResizeViewport(ctx, size))
		page, err = e.Click(ctx, refNamed(t, page, "Sticky"))
		liveCheck(t, err)
		total++
		var ignored any
		liveCheck(t, e.evaluate(ctx, e.world, "scrollTo(0,0);true", &ignored))
		frame, err := e.CaptureManualFrame(ctx)
		liveCheck(t, err)
		_, err = e.ApplyManualInput(ctx, frame, b.ManualInput{Kind: "scroll", X: 230, Y: 230, DeltaY: 220})
		liveCheck(t, err)
		var scroll int
		liveCheck(t, e.evaluate(ctx, e.world, "scrollY", &scroll))
		if scroll != 220 {
			t.Fatalf("wheel moved %d CSS pixels", scroll)
		}
		frame, err = e.CaptureManualFrame(ctx)
		liveCheck(t, err)
		page, err = e.ApplyManualInput(ctx, frame, b.ManualInput{Kind: "pointer_click", X: size.Width - 75, Y: 350})
		liveCheck(t, err)
		total += 10
		if page.Title != strconv.Itoa(total) {
			t.Fatalf("scrolled target at %v: %s", size, page.Title)
		}
		// With a nonzero scroll offset the screencast metadata must still
		// match the CSS visual viewport immediately before dispatch.
		stream, stop := context.WithCancel(ctx)
		frames := make(chan b.LiveFrame, 1)
		done := make(chan error, 1)
		go func() {
			done <- e.StreamFrames(stream, func(f b.LiveFrame) {
				if f.Anchor != "" {
					select {
					case frames <- f:
					default:
					}
				}
			})
		}()
		var live b.LiveFrame
		select {
		case live = <-frames:
		case err := <-done:
			stop()
			t.Fatalf("stream ended early: %v", err)
		case <-ctx.Done():
			stop()
			t.Fatal(ctx.Err())
		}
		_, outside := e.ApplyLiveInput(ctx, live, b.LiveInput{Kind: "pointer_click", X: size.Width, Y: 350})
		clicked, err := e.ApplyLiveInput(ctx, live, b.LiveInput{Kind: "pointer_click", X: size.Width - 75, Y: 350})
		stop()
		if stopped := <-done; !errors.Is(stopped, context.Canceled) {
			t.Fatal(stopped)
		}
		liveCheck(t, err)
		total += 10
		if !errors.Is(outside, b.ErrInvalid) || clicked.Page.Title != strconv.Itoa(total) {
			t.Fatalf("live hit at %v: %s, boundary error %v", size, clicked.Page.Title, outside)
		}
		ground := func(_ context.Context, img media.ModelImage, _ string) (b.Grounding, error) {
			if img.Width != size.Width || img.Height != size.Height || !media.ValidModelImage(img, img.Data) {
				t.Fatalf("unexpected model image %dx%d", img.Width, img.Height)
			}
			return b.Grounding{Status: "ok", X: 245 * 1000 / (img.Width - 1), Y: 32 * 1000 / (img.Height - 1)}, nil
		}
		page, err = e.ActTarget(ctx, b.Action{Kind: "click", Look: "Sticky", Ground: ground})
		liveCheck(t, err)
		total++
		if page.Title != strconv.Itoa(total) {
			t.Fatalf("sticky target at %v: %s", size, page.Title)
		}
		page, err = e.ExecuteStep(ctx, b.Step{Kind: "scroll", Direction: "down", Pages: 1}, nil)
		liveCheck(t, err)
		liveCheck(t, e.evaluate(ctx, e.world, "scrollY", &scroll))
		if scroll != 220+size.Height {
			t.Fatalf("page scrolled to %d", scroll)
		}
	}
	phone := b.Viewport{Width: 393, Height: 713}
	popup, err := e.Click(ctx, refNamed(t, page, "Popup"))
	liveCheck(t, err)
	if popup.URL != "http://parent.test/popup" {
		t.Fatalf("popup not active: %q", popup.URL)
	}
	checkSize(phone)
	_, err = e.NewTab(ctx, "http://parent.test/other", "")
	liveCheck(t, err)
	checkSize(phone)
	liveCheck(t, e.ResizeViewport(ctx, b.DefaultViewport()))
	_, err = e.SwitchTab(ctx, original, "")
	liveCheck(t, err)
	checkSize(b.DefaultViewport())
}

func TestViewportRejectionRestoresAllTabs(t *testing.T) {
	e := &engine{slot: make(chan struct{}, 1), closed: make(chan struct{})}
	e.documents = newDocumentGuard(&e.pipe)
	e.documents.setTarget("current")
	e.documents.setSession("main")
	e.documents.pages["other"] = &pageDocument{session: "other"}
	commands, replies := startTestProtocol(t, &e.pipe, e.handleCDPFrame)
	done := make(chan error, 1)
	go func() { done <- e.ResizeViewport(t.Context(), b.Viewport{Width: 393, Height: 713}) }()
	query := receiveCDPCommand(t, commands)
	if query.Method != "Emulation.getScreenInfos" || query.Session != "main" {
		t.Fatalf("screen query: %+v", query)
	}
	screen := map[string]any{"id": "display", "isPrimary": true, "width": 800, "height": 600}
	sendCDPFrame(t, replies, map[string]any{"id": query.ID, "result": map[string]any{"screenInfos": []any{screen}}})
	for i, session := range []string{"main", "other", "main", "other"} {
		width, scale := 393, 2
		if i >= 2 {
			width, scale = 960, 1
		}
		if session == "main" {
			change := receiveCDPCommand(t, commands)
			display := change.Params.(map[string]any)
			if change.Method != "Emulation.updateScreen" || display["screenId"] != "display" || display["width"] != float64(800*scale) || display["height"] != float64(600*scale) || display["devicePixelRatio"] != float64(scale) {
				t.Fatalf("screen update: %+v", change)
			}
			sendCDPFrame(t, replies, map[string]any{"id": change.ID, "result": map[string]any{}})
		}
		command := receiveCDPCommand(t, commands)
		metrics := command.Params.(map[string]any)
		if command.Method != "Emulation.setDeviceMetricsOverride" || command.Session != session || metrics["width"] != float64(width) || metrics["deviceScaleFactor"] != float64(scale) || metrics["mobile"] != false {
			t.Fatalf("unexpected command: %+v", command)
		}
		response := map[string]any{"id": command.ID, "result": map[string]any{}}
		if i == 1 {
			response["error"] = map[string]int{"code": -32000}
		}
		sendCDPFrame(t, replies, response)
	}
	if err := <-done; err == nil || e.documents.viewport != b.DefaultViewport() || e.pipe.err() != nil {
		t.Fatalf("failed rollback: %v, %+v, %v", err, e.documents.viewport, e.pipe.err())
	}
}

func TestViewportLargePNG(t *testing.T) {
	l := viewportLauncher(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	store, err := sqlitepkg.Open(ctx, filepath.Join(t.TempDir(), "browser.sqlite"), policies.New())
	liveCheck(t, err)
	defer store.Close()
	liveCheck(t, store.Migrate(ctx))
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	liveCheck(t, err)
	files, err := snapshots.NewFileSnapshots(store, t.TempDir())
	liveCheck(t, err)
	defer files.Close()
	life, stop := context.WithCancel(ctx)
	launcher := &previewTestLauncher{Launcher: l}
	m := browser.New(life, store, launcher, browser.WithSnapshots(files))
	defer func() { stop(); m.Wait() }()
	const id = "large-preview"
	open, _, err := m.OpenManual(ctx, session.ID, id)
	liveCheck(t, err)
	size := b.Viewport{Width: 599, Height: 1200}
	_, err = m.LiveStreamSnapshot(ctx, session.ID, id, b.StreamObserve, &size)
	liveCheck(t, err)
	run, err := m.Act(ctx, session.ID, id, b.User, b.Action{Kind: "navigate", URL: "http://parent.test/noise", Revision: open.Run.Revision})
	liveCheck(t, err)
	e := launcher.engine
	var ok bool
	liveCheck(t, e.evaluate(ctx, e.world, `(()=>{
		const c=document.createElement('canvas'); c.width=1198;c.height=2400;
		c.style='width:599px;height:1200px';document.body.replaceChildren(c);
		document.body.style='margin:0;height:1200px;overflow:hidden';
		const g=c.getContext('2d'), f=g.createImageData(c.width,c.height);
		for(let i=0;i<f.data.length;i+=4){
			f.data[i]=Math.random()*255;f.data[i+1]=Math.random()*255;f.data[i+2]=Math.random()*255;f.data[i+3]=255;
		}
		g.putImageData(f,0,0);return true
	})()`, &ok))
	_, err = m.Act(ctx, session.ID, id, b.User, b.Action{Kind: "close", Revision: run.Run.Revision})
	liveCheck(t, err)
	preview, err := m.Preview(ctx, session.ID, id, "")
	liveCheck(t, err)
	picture := preview.PNG
	cfg, err := png.DecodeConfig(bytes.NewReader(picture))
	liveCheck(t, err)
	if len(picture) <= b.StandardSnapshotBytes || len(picture) > size.PNGByteLimit() || cfg.Width != 1198 || cfg.Height != 2400 {
		t.Fatalf("PNG: %dx%d, %d bytes", cfg.Width, cfg.Height, len(picture))
	}
	t.Logf("PNG %dx%d, %d bytes", cfg.Width, cfg.Height, len(picture))
}
