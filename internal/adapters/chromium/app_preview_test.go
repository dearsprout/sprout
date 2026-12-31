package chromium

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
)

func TestAppPreviewRunsQueriesOfflineAndRejectsWrites(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	var requests atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); _, _ = w.Write([]byte("external")) }))
	defer fixture.Close()
	launcher := &Launcher{config: Config{Executable: executable, ProfileDir: filepath.Join(t.TempDir(), "profiles")}, testHosts: map[string]string{"preview.test:80": fixture.Listener.Addr().String()}}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	control, err := launcher.launch(ctx, newProxyScope())
	if err != nil {
		t.Fatal(err)
	}
	_, err = control.Navigate(ctx, "http://preview.test/")
	control.Close()
	if err != nil || requests.Load() == 0 {
		t.Fatalf("fixture control: %v", err)
	}
	before := requests.Load()
	var queries int
	source := appsdata.PreviewSource{HTML: `<!doctype html><html><head><style>body{margin:0;background:red}</style></head><body>
<span>颜色预览</span><img src="http://preview.test/image"><script>
(async()=>{
 if(sproutApp.version!==1||!Object.isFrozen(sproutApp))throw new Error('invalid app version');
 if(!/^[a-f0-9]{32}$/.test(sproutApp.newActionId()))throw new Error('invalid action id');
 fetch('http://preview.test/fetch').catch(()=>{});
 window.open('http://preview.test/popup');
 try { await sproutApp.action('write'); document.body.style.background='purple'; return; } catch {}
 try { await sproutApp.task('task'); document.body.style.background='purple'; return; } catch {}
 const reply=await sproutApp.query('read', {key:'saved'});
 document.body.style.background=reply.data.color;
})();</script></body></html>`, Query: func(_ context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
		queries++
		if name != "read" || string(args) != `{"key":"saved"}` {
			t.Fatalf("query: %s %s", name, args)
		}
		return json.RawMessage(`{"data":{"color":"rgb(0, 180, 90)"},"revision":3}`), nil
	}}
	data, err := launcher.RenderAppPreview(ctx, source, appsdata.PreviewVariant{Layout: "desktop", Theme: "light"})
	if err != nil {
		t.Fatal(err)
	}
	image, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := image.At(320, 200).RGBA()
	if image.Bounds().Dx() != 1440 || image.Bounds().Dy() != 900 || r != 0 || g/257 != 180 || b/257 != 90 || queries != 1 {
		t.Fatalf("render did not show query result: bounds=%v rgb=%d,%d,%d queries=%d", image.Bounds(), r/257, g/257, b/257, queries)
	}
	if requests.Load() != before {
		t.Fatal("preview made outbound requests")
	}
	profiles, err := os.ReadDir(launcher.config.ProfileDir)
	if err != nil || len(profiles) != 0 {
		t.Fatalf("profile leak: %v %v", profiles, err)
	}
}

func TestAppAnimationSettlement(t *testing.T) {
	exe := os.Getenv("SPROUT_TEST_CHROMIUM")
	if exe == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	launcher := New(Config{Executable: exe, ProfileDir: filepath.Join(t.TempDir(), "profiles")})
	const page = `<!doctype html><head><style>
	body{margin:0}main{width:360px;height:300px;background:red}canvas{display:block}
	@keyframes pulse{from{transform:translateX(0)}to{transform:translateX(1px)}}
	</style></head><body><main><canvas width="360" height="240"></canvas><svg><circle/></svg><span>10</span></main>
	<script>const main=document.querySelector('main'),green='rgb(0,180,90)';`
	for _, tc := range []struct {
		name, script string
	}{
		{"particles", `main.style.background=green;requestAnimationFrame(function draw(){
			const dot=document.createElement("i");dot.style="display:block;background:blue;width:3px;height:3px";
			main.querySelector("i")?.remove();main.append(dot);requestAnimationFrame(draw);
		})`},
		{"text", `main.style.background=green;requestAnimationFrame(function draw(t){
			document.querySelector("span").firstChild.data=String(t);requestAnimationFrame(draw);
		})`},
		{"style", `requestAnimationFrame(function draw(t){
			main.style.transform='rotateY('+Math.sin(t)+'deg)';
			main.style.background=green;
			requestAnimationFrame(draw);
		})`},
		{"attributes", `main.style.background=green;
			setInterval(()=>document.body.dataset.time=Date.now(),40);
			requestAnimationFrame(function draw(t){
				document.querySelector('circle').setAttribute('cx', t%100);
				requestAnimationFrame(draw);
			})`},
		{"css", `main.style.background=green;main.style.animation='pulse .2s infinite alternate'`},
		{"canvas", `main.style.background='transparent';main.replaceChildren(main.querySelector('canvas'));
			const ctx=document.querySelector('canvas').getContext('2d');let x=0;
			requestAnimationFrame(function draw(t){
				ctx.fillStyle=green;ctx.fillRect(0,0,360,240);
				ctx.fillStyle='blue';ctx.fillRect((x++%2)*50,0,8,8);
				requestAnimationFrame(draw);
			})`},
		{"countdown", `let seconds=10;setInterval(()=>{
			document.querySelector('span').textContent=--seconds;
			main.style.background=green;
		},1000)`},
		{"slow frames", `const raf=requestAnimationFrame.bind(window);
			window.requestAnimationFrame=f=>setTimeout(()=>raf(f),310);
			requestAnimationFrame(()=>requestAnimationFrame(function draw(t){
				main.style.background=green;main.style.setProperty('--angle',t);
				requestAnimationFrame(draw);
			}))`},
		{"content during paint", `const raf=requestAnimationFrame.bind(window);
			window.requestAnimationFrame=f=>raf(t=>{
				window.requestAnimationFrame=raf;
				document.querySelector('span').textContent='new content';
				setTimeout(()=>main.style.background=green,180);
				f(t);
			})`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			src := appsdata.PreviewSource{HTML: page + tc.script + `</script></body>`}
			view := appView{width: 390, height: 844, audit: true}
			if tc.name == "countdown" {
				// Let the first tick land inside the deferred first-query window.
				src.Query = func(context.Context, string, json.RawMessage) (json.RawMessage, error) {
					t.Fatal("unexpected query")
					return nil, nil
				}
			}
			start := time.Now()
			f, err := launcher.renderApp(ctx, src, "light", view)
			t.Logf("frame %v, content_changing=%t", time.Since(start).Round(time.Millisecond), f.ContentChanging)
			if (tc.name == "particles" || tc.name == "text" || tc.name == "canvas" || tc.name == "css" || tc.name == "style" || tc.name == "attributes") && !f.ContentChanging {
				t.Error("missing animation hint")
			}
			if err != nil || !f.Settled || f.SettleError != "" || len(f.RenderIssues())+len(f.Errors) != 0 {
				f.PNG = nil
				t.Fatalf("animation failed: %+v %v", f, err)
			}
			img, err := png.Decode(bytes.NewReader(f.PNG))
			if err != nil {
				t.Fatal(err)
			}
			r, g, b, _ := img.At(180, 180).RGBA()
			if r != 0 || g/257 != 180 || b/257 != 90 {
				t.Fatalf("captured before paint: %d,%d,%d", r/257, g/257, b/257)
			}
		})
	}
}

func TestAppVisibleContent(t *testing.T) {
	exe := os.Getenv("SPROUT_TEST_CHROMIUM")
	if exe == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	launcher := New(Config{Executable: exe, ProfileDir: filepath.Join(t.TempDir(), "profiles")})
	const page = `<!doctype html><html><head><style>html,body{background:#295ab7;margin:0}</style></head><body>`
	for _, tc := range []struct {
		name, html string
		empty      bool
	}{
		{"color only", "", true},
		{"hidden", `<p hidden>隐藏</p><p style="visibility:hidden">隐形</p><div style="opacity:0"><b>透明</b></div><div style="position:fixed;top:150vh">移出视口</div><p style="width:0;height:0;overflow:hidden">零尺寸</p>`, true},
		{"empty canvas", `<canvas></canvas>`, true},
		{"same pixels", `<div style="background:#295ab7;height:80px"></div>`, true},
		{"background", `<div style="background:yellow;height:40px"></div>`, false},
		{"border", `<div style="border:2px solid red;height:50px"></div>`, false},
		{"svg", `<svg width="80" height="120"><circle cx="40" cy="40" r="30" fill="red"/></svg>`, false},
		{"late text", `<script>setTimeout(()=>document.body.textContent="已就绪",900)</script>`, false},
		{"late canvas", `<canvas></canvas><script>setTimeout(()=>document.querySelector('canvas').getContext('2d').fillRect(20,20,40,80),900)</script>`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			f, err := launcher.renderApp(ctx, appsdata.PreviewSource{HTML: page + tc.html + `</body></html>`}, "light", appView{width: 390, height: 844, audit: true})
			issues := strings.Join(f.RenderIssues(), "，")
			if err != nil || f.Blank != tc.empty || !f.Settled || len(f.PNG) == 0 || tc.empty && issues != "首屏没有可见内容" || !tc.empty && (issues != "" || blankPreview(f.PNG)) {
				f.PNG = nil
				t.Fatalf("visibility: %+v %v", f, err)
			}
		})
	}
}

func TestAppPreviewRejectsBlankAndUnreadyCards(t *testing.T) {
	exe := os.Getenv("SPROUT_TEST_CHROMIUM")
	if exe == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	l := New(Config{Executable: exe, ProfileDir: filepath.Join(t.TempDir(), "profiles")})
	for _, tc := range []struct{ name, body, reason string }{
		{"color", "", "首屏没有可见内容"},
		{"flat pixels", `<div style="position:absolute;top:50%;width:80px;height:40px;background:#168947"></div>`, "首屏没有可见内容"},
		{"fonts", `文字<script>Object.defineProperty(document.fonts,"ready",{value:new Promise(()=>{})})</script>`, "字体未加载完成"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			src := appsdata.PreviewSource{HTML: `<!doctype html><head></head><body style="background:#168947">` + tc.body + `</body>`}
			data, err := l.RenderAppPreview(ctx, src, appsdata.PreviewVariant{Layout: "phone", Theme: "light"})
			if err == nil || !strings.Contains(err.Error(), tc.reason) || len(data) != 0 {
				t.Fatalf("card: %v, bytes=%d", err, len(data))
			}
		})
	}
}

func TestAppAnimationAfterSampleAndResize(t *testing.T) {
	exe := os.Getenv("SPROUT_TEST_CHROMIUM")
	if exe == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	l := New(Config{Executable: exe, ProfileDir: filepath.Join(t.TempDir(), "profiles")})
	src := appsdata.PreviewSource{HTML: `<!doctype html><head></head><body><main>初始</main></body>`}
	sample := &appsdata.AuditSample{Script: `const main=document.querySelector("main");
		main.style.height="1400px";requestAnimationFrame(function draw(t){
			main.textContent=String(t);
			if(innerHeight>1000)main.style.background="rgb(0,180,90)";
			requestAnimationFrame(draw);
		});`}
	f, err := l.renderApp(t.Context(), src, "light", appView{width: 390, height: 844, audit: true, sample: sample})
	if err != nil || len(f.RenderIssues())+len(f.Errors) > 0 || !f.ContentChanging || f.Height < 1400 {
		f.PNG = nil
		t.Fatalf("sample: %+v %v", f, err)
	}
	img, err := png.Decode(bytes.NewReader(f.PNG))
	if err != nil {
		t.Fatal(err)
	}
	_, g, _, _ := img.At(160, 1200).RGBA()
	if g/257 != 180 {
		t.Fatal("sample not painted after resize")
	}
}

func TestAppIncompleteSettlement(t *testing.T) {
	exe := os.Getenv("SPROUT_TEST_CHROMIUM")
	if exe == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	launcher := New(Config{Executable: exe, ProfileDir: filepath.Join(t.TempDir(), "profiles")})
	for _, tc := range []struct {
		name, script, reason string
	}{
		{"fonts", `Object.defineProperty(document.fonts,"ready",{value:new Promise(()=>{})})`, "字体未加载完成"},
		{"query", `sproutApp.query("secret_page_data")`, "查询未返回"},
		{"paint", `window.requestAnimationFrame=()=>0`, "首屏绘制未完成"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			defer slog.SetDefault(previous)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			src := appsdata.PreviewSource{HTML: `<!doctype html><head></head><body><main>secret_page_data</main><script>` + tc.script + `</script></body>`}
			if tc.name == "query" {
				src.Query = func(ctx context.Context, _ string, _ json.RawMessage) (json.RawMessage, error) {
					<-ctx.Done()
					return nil, ctx.Err()
				}
			}
			f, err := launcher.renderApp(ctx, src, "dark", appView{width: 390, height: 844, audit: true})
			if err != nil || f.Settled || !strings.Contains(f.SettleError, tc.reason) || !strings.Contains(logs.String(), tc.reason) || strings.Contains(logs.String(), "secret_page_data") {
				f.PNG = nil
				t.Fatalf("expected %q: %+v %v logs=%s", tc.reason, f, err, logs.String())
			}
		})
	}
}

func TestAppPreviewCapturesVisibleContentDespitePageErrors(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	launcher := New(Config{Executable: executable, ProfileDir: filepath.Join(t.TempDir(), "profiles")})
	for _, tt := range []struct {
		name, script, log string
	}{
		{"syntax", `$("round-form").addEventListener("submit", (e) => {await action("record_round", {});});`, "script_errors=1"},
		{"runtime", `throw new Error("secret_page_data")`, "script_errors=1"},
		{"rejection", `Promise.reject("secret_page_data")`, "unhandled_rejections=1"},
		{"read only", `sproutApp.action("secret_page_data");sproutApp.task("secret_page_data");`, "read_only_denials=2"},
		{"query", `sproutApp.query("secret_page_data").catch(()=>document.querySelector('main').style.background='rgb(0,180,90)')`, "query_errors=1"},
		{"changing", `setInterval(()=>document.querySelector('main').textContent=Date.now(),40)`, "level=INFO msg=\"app preview captured during animation\""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			defer slog.SetDefault(previous)
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			page := `<!doctype html><head><style>main{height:300px;background:rgb(0,180,90)}</style></head><body><main>计分</main><script>` + tt.script + `</script></body>`
			if tt.name == "query" {
				page = strings.Replace(page, "background:rgb(0,180,90)", "background:red", 1)
			}
			data, err := launcher.RenderAppPreview(ctx, appsdata.PreviewSource{HTML: page}, appsdata.PreviewVariant{Layout: "desktop", Theme: "light"})
			if err != nil {
				t.Fatal(err)
			}
			img, err := png.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			r, g, b, _ := img.At(320, 200).RGBA()
			if img.Bounds().Dx() != 1440 || img.Bounds().Dy() != 900 || r != 0 || g/257 != 180 || b/257 != 90 {
				t.Fatalf("missing page pixels: %v %d %d %d", img.Bounds(), r, g, b)
			}
			if !strings.Contains(logs.String(), tt.log) || strings.Contains(logs.String(), "secret_page_data") {
				t.Fatalf("diagnostic summary: %s", logs.String())
			}
		})
	}
	if data, err := launcher.RenderAppPreview(t.Context(), appsdata.PreviewSource{HTML: `<!doctype html><head></head><body><script>const = 0</script></body>`}, appsdata.PreviewVariant{Layout: "desktop", Theme: "light"}); err == nil || len(data) > 0 {
		t.Fatal("blank page accepted")
	}
}

func TestAppPreviewWaitsForDelayedFirstQueryAndLastPaint(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	launcher := New(Config{Executable: executable, ProfileDir: filepath.Join(t.TempDir(), "profiles")})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var queries int
	source := appsdata.PreviewSource{HTML: `<!doctype html><head><style>
	body{background:red} @media(min-width:1200px){body.loaded{background:rgb(0,180,90)}}
	</style></head><body>正在读取…<script>
	addEventListener("load",()=>setTimeout(async()=>{
	  const [a,b]=await Promise.all([sproutApp.query("table"),sproutApp.query("rounds")]);
	  if(a.data!==1 || b.data!==2)return;
	  setTimeout(()=>{document.body.textContent="正在计算…";
	    setTimeout(()=>{document.body.className="loaded";document.body.textContent="已加载";},180);
	  },180);
	},550));
	</script></body>`, Query: func(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
		queries++
		if name == "rounds" {
			time.Sleep(350 * time.Millisecond)
			return json.RawMessage(`{"data":2}`), nil
		}
		return json.RawMessage(`{"data":1}`), nil
	}}
	data, err := launcher.RenderAppPreview(ctx, source, appsdata.PreviewVariant{Layout: "desktop", Theme: "light"})
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := img.At(1439, 899).RGBA()
	if queries != 2 || r != 0 || g/257 != 180 || b/257 != 90 {
		t.Fatalf("captured loading or narrow layout: queries=%d, rgb=%d,%d,%d", queries, r/257, g/257, b/257)
	}
}

func TestAppPreviewDoesNotCacheUnacknowledgedRead(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	launcher := New(Config{Executable: executable, ProfileDir: filepath.Join(t.TempDir(), "profiles")})
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	called := false
	source := appsdata.PreviewSource{HTML: `<!doctype html><head></head><body>正在读取…<script>
	// Freeze the next paint: neither the view nor its delivery acknowledgement can run.
	window.requestAnimationFrame=()=>0;
	sproutApp.query("table").then(()=>requestAnimationFrame(()=>document.body.textContent="计分"));
	</script></body>`, Query: func(context.Context, string, json.RawMessage) (json.RawMessage, error) {
		called = true
		return json.RawMessage(`{"data":1}`), nil
	}}
	data, err := launcher.RenderAppPreview(ctx, source, appsdata.PreviewVariant{Layout: "desktop", Theme: "light"})
	if !called || err == nil || !strings.Contains(err.Error(), "页面未确认接收 1 个查询结果") || len(data) > 0 {
		t.Fatalf("unacknowledged read: called=%t bytes=%d err=%v", called, len(data), err)
	}
}

func TestPhoneCardCrop(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows []int
		want image.Rectangle
	}{
		{"centered", []int{764, 923}, image.Rect(0, 584, 780, 1104)},
		{"offset content", []int{600, 699}, image.Rect(0, 390, 780, 910)},
		{"last row of top strip", []int{519, 1100}, image.Rect(0, 0, 780, 520)},
		{"exact fit", []int{520, 1039}, image.Rect(0, 520, 780, 1040)},
		{"too tall", []int{600, 1120}, image.Rect(0, 568, 780, 1088)},
		{"bottom edge", []int{1650, 1687}, image.Rect(0, 1168, 780, 1688)},
		{"flat", nil, image.Rectangle{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			screen := image.NewRGBA(image.Rect(0, 0, 780, 1688))
			for _, y := range tc.rows {
				screen.SetRGBA(779, y, color.RGBA{G: 255, A: 255})
			}
			if got := phoneCardCrop(screen); got != tc.want {
				t.Fatalf("crop = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPhonePreviewSettlesOnCenteredContent(t *testing.T) {
	exe := os.Getenv("SPROUT_TEST_CHROMIUM")
	if exe == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	launcher := New(Config{Executable: exe, ProfileDir: filepath.Join(t.TempDir(), "profiles")})
	source := appsdata.PreviewSource{HTML: `<!doctype html><head><style>
	html,body{margin:0;background:#295ab7}
	body{min-height:100vh;display:grid;place-items:center}
	main{width:160px;height:80px;background:#00ff00}
	</style></head><body><main></main></body>`}
	start := time.Now()
	data, err := launcher.RenderAppPreview(t.Context(), source, appsdata.PreviewVariant{Layout: "phone", Theme: "light"})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed >= 6*time.Second {
		t.Fatalf("centered card exhausted the settle window: %v", elapsed)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 780 || img.Bounds().Dy() != 520 {
		t.Fatal(img.Bounds())
	}
	for _, y := range []int{179, 180, 339, 340} {
		_, g, _, _ := img.At(390, y).RGBA()
		if (g == 65535) != (y >= 180 && y < 340) {
			t.Fatalf("expected centered 160px band, green at y=%d: %d", y, g)
		}
	}
}

func TestPhonePreviewClipsFullBleedPosterAtNativeScale(t *testing.T) {
	exe := os.Getenv("SPROUT_TEST_CHROMIUM")
	if exe == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	launcher := New(Config{Executable: exe, ProfileDir: filepath.Join(t.TempDir(), "profiles")})
	source := appsdata.PreviewSource{HTML: `<!doctype html><html><head><style>
	.sp-poster{--poster:#f00;height:1100px}
	h1{height:40px;background:#00f}
	#edge{position:absolute;top:calc(var(--sprout-safe-top) + 259px);height:1px;width:100%;background:#0ff}
	</style></head><body><main class="sp-page"><header class="sp-poster"><h1>标题</h1><div id="edge"></div></header></main>
	<script>
	addEventListener("load",()=>requestAnimationFrame(()=>{
	  if(innerWidth===390 && innerHeight===844 && devicePixelRatio===2 && matchMedia('(prefers-color-scheme: dark)').matches)
	    document.querySelector('.sp-poster').style.setProperty('--poster','#0f0');
	}));
	</script></body></html>`}
	data, err := launcher.RenderAppPreview(t.Context(), source, appsdata.PreviewVariant{Layout: "phone", Theme: "dark"})
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 780 || img.Bounds().Dy() != 520 {
		t.Fatal(img.Bounds())
	}
	for _, point := range [][5]int{{0, 0, 0, 255, 0}, {779, 0, 0, 255, 0}, {680, 47, 0, 255, 0}, {680, 48, 0, 0, 255}, {680, 127, 0, 0, 255}, {680, 519, 0, 255, 255}} {
		r, g, b, _ := img.At(point[0], point[1]).RGBA()
		if int(r/257) != point[2] || int(g/257) != point[3] || int(b/257) != point[4] {
			t.Fatalf("phone pixel %v: got %d,%d,%d", point, r/257, g/257, b/257)
		}
	}
}

func TestPhoneAuditScrollEvidence(t *testing.T) {
	exe := os.Getenv("SPROUT_TEST_CHROMIUM")
	if exe == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	l := New(Config{Executable: exe, ProfileDir: filepath.Join(t.TempDir(), "profiles")})
	for _, tc := range []struct {
		name, css string
		covered   bool
	}{
		{"covered", "", true},
		{"reserved", "main{padding-bottom:100px}", false},
		{"own scroller", "main{height:610px;overflow:auto}body{overflow:hidden}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := appsdata.PreviewSource{HTML: `<!doctype html><html><head><style>
 body{margin:0}main{background:white}nav{position:fixed;bottom:34px;left:0;right:0;height:80px;background:red}
 ` + tc.css + `</style></head><body><main><div style="height:1400px">first</div><button style="width:100%;height:44px">last</button></main><nav>bottom</nav>
 <script>
 onload=()=>setTimeout(()=>{
   const coarse=matchMedia('(pointer:coarse)').matches;
   if(innerWidth!==390||innerHeight!==844||devicePixelRatio!==2||!navigator.maxTouchPoints||!coarse)
     throw Error([innerWidth,innerHeight,devicePixelRatio,navigator.maxTouchPoints,coarse].join(","));
 },150);
 </script></body></html>`}
			f, err := l.renderApp(t.Context(), src, "light", appView{width: 390, height: 844, audit: true})
			if err != nil || len(f.Errors) > 0 || f.TailEvidence != tc.covered || len(f.RenderIssues()) != 0 {
				t.Fatal(err, f.Errors, f.RenderIssues(), f.TailEvidence)
			}
			pixels, err := png.Decode(bytes.NewReader(f.PNG))
			if err != nil {
				t.Fatal(err)
			}
			if pixels.At(300, 10) != pixels.At(300, 120) {
				t.Fatal("audit added a tinted top bar")
			}
			img, err := png.DecodeConfig(bytes.NewReader(f.PNG))
			want := 844
			if tc.covered {
				want += 228
			}
			if err != nil || img.Width != 390 || img.Height != want {
				t.Fatal(err, img)
			}
		})
	}
}

func TestImmersiveAppSafeAreas(t *testing.T) {
	exe := os.Getenv("SPROUT_TEST_CHROMIUM")
	if exe == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	l := New(Config{Executable: exe, ProfileDir: filepath.Join(t.TempDir(), "profiles")})
	for _, unsafe := range []bool{false, true} {
		css := ""
		if unsafe {
			css = "body.sp-immersive > .sp-dock{bottom:0;padding-bottom:0}"
		}
		src := appsdata.PreviewSource{HTML: `<!doctype html><html><head><style>button{display:block;height:48px} ` + css + `</style></head>
 <body class="sp-immersive"><main class="sp-page"><header class="sp-poster">Title</header><div style="height:1200px"></div><button>Last item</button></main>
 <nav class="sp-dock"><button>Switch tab</button></nav>
 <script>onload=()=>setTimeout(()=>{
 const box=s=>document.querySelector(s).getBoundingClientRect();
 if(Math.abs(box('header').top)>1||box('main').bottom!==innerHeight)throw Error('viewport clipped');
 },150)</script></body></html>`}
		f, err := l.renderApp(t.Context(), src, "light", appView{width: 390, height: 844, audit: true})
		if err != nil || len(f.Errors) != 0 || f.TailEvidence || len(f.RenderIssues()) != 0 || (len(f.Obscured) > 0) != unsafe {
			t.Fatal(unsafe, err, f.Errors, f.RenderIssues(), f.TailEvidence)
		}
	}
}
