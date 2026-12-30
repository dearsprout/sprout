package chromium

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
)

func TestSampleAuditFrames(t *testing.T) {
	exe := os.Getenv("SPROUT_TEST_CHROMIUM")
	if exe == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	l := New(Config{Executable: exe, ProfileDir: filepath.Join(t.TempDir(), "profiles")})
	const page = `<!doctype html><html><head><style>
	body{margin:0;background:#eee}
	main{height:100px;background:#f00}
	main.loaded{background:#00f}
	:root[data-theme=dark] main.loaded{background:#0f0}
	</style></head><body><main><input><button>生成</button></main>`
	t.Run("static", func(t *testing.T) {
		src := appsdata.PreviewSource{HTML: page + `<script>
		const main=document.querySelector('main');
		addEventListener('load',()=>setTimeout(()=>{
			document.querySelector('button').onclick=()=>setTimeout(()=>{
				main.className='loaded';
				main.style.height=document.querySelector('input').value+'px';
			},160);
		},140));
		</script></body></html>`}
		sample := &appsdata.AuditSample{Script: `
			if(window===parent || self.origin!=='null' || innerWidth!==390 || innerHeight!==844)throw Error('wrong frame');
			const literal="</script><script>throw Error('interpolated')</script>";
			requestAnimationFrame(function animate(t){
				document.body.style.setProperty('--progress', t);
				requestAnimationFrame(animate);
			});
			document.querySelector('input').value='1600';
			document.querySelector('button').click();`}
		frames, err := l.RenderAppAudit(t.Context(), src, sample)
		if err != nil {
			t.Fatal(err)
		}
		checkSampleFrames(t, frames, 1600+91+34)
	})
	t.Run("dynamic", func(t *testing.T) {
		initial, populated := 0, 0
		src := appsdata.PreviewSource{Dynamic: true, HTML: page + `<script>
		  sproutApp.query('read').then(({data})=>{
		    const main=document.querySelector('main');
		    if(data){main.className='loaded';main.style.height='3000px'}
		  });
		</script></body></html>`, Query: func(context.Context, string, json.RawMessage) (json.RawMessage, error) {
			initial++
			return json.RawMessage(`{"data":false}`), nil
		}}
		sample := &appsdata.AuditSample{Query: func(context.Context, string, json.RawMessage) (json.RawMessage, error) {
			populated++
			return json.RawMessage(`{"data":true}`), nil
		}}
		frames, err := l.RenderAppAudit(t.Context(), src, sample)
		if err != nil {
			t.Fatal(err)
		}
		checkSampleFrames(t, frames, 2400)
		if initial != 4 || populated != 2 {
			t.Fatalf("query isolation: initial=%d sample=%d", initial, populated)
		}
	})
	t.Run("script-errors", func(t *testing.T) {
		src := appsdata.PreviewSource{HTML: page + `</body></html>`}
		for _, tc := range []struct{ script, want string }{
			{`throw new Error('missing input')`, "missing input"},
			{`await run()`, "SyntaxError"},
			{`sproutApp.action('write').catch(()=>{})`, "read-only bridge denied write"},
			{`fetch("https://invalid.test/").catch(()=>{throw Error("offline")})`, "offline"},
		} {
			f, err := l.renderApp(t.Context(), src, "light", appView{width: 390, height: 844, audit: true, sample: &appsdata.AuditSample{Script: tc.script}})
			if err != nil || !strings.Contains(strings.Join(f.Errors, " "), tc.want) {
				t.Fatalf("want %q: %v %v", tc.want, f.Errors, err)
			}
		}
	})
}

func checkSampleFrames(t *testing.T, frames []appsdata.Frame, height int) {
	t.Helper()
	if len(frames) != 6 {
		t.Fatalf("%d frames", len(frames))
	}
	for i, f := range frames {
		w, h, state := 390, 844, "initial"
		if i == 2 || i == 3 {
			w, h = 1280, 800
		}
		if i >= 4 {
			h, state = height, "sample"
		}
		if f.State != state || f.Width != w || f.Height != h || f.Theme != []string{"light", "dark"}[i%2] || f.Blank || !f.Settled || len(f.Errors) != 0 {
			f.PNG = nil
			t.Fatalf("frame %d: %+v", i, f)
		}
		img, err := png.Decode(bytes.NewReader(f.PNG))
		if err != nil || img.Bounds().Dx() != w || img.Bounds().Dy() != h {
			t.Fatalf("frame %d: expected %d×%d: %v", i, w, h, err)
		}
		y := 140
		if i == 2 || i == 3 {
			y = 100
		}
		if i >= 4 {
			y = h - 36
		}
		r, g, b, _ := img.At(389, y).RGBA()
		if (i < 4 && r != 65535) || (i == 4 && b != 65535) || (i == 5 && g != 65535) {
			t.Fatalf("frame %d missing content at %d: rgb=%d,%d,%d", i, y, r, g, b)
		}
	}
}
