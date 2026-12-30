package chromium

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/features/apps/builder"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
)

func TestAppAudit(t *testing.T) {
	exe := os.Getenv("SPROUT_TEST_CHROMIUM")
	if exe == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	l := &Launcher{config: Config{Executable: exe, ProfileDir: filepath.Join(t.TempDir(), "profiles")}}
	t.Run("inline-illustrations", func(t *testing.T) {
		src := dynamicdata.Source{Title: "插图", HTML: `<!doctype html><html lang="zh-CN"><head></head>
			<body><main class="sp-page"><img class="sp-art" src="sprout-icon:purse"><img class="sp-art"></main>
			<script>
				document.images[1].src = 'sprout-icon:metro';
				addEventListener('load', () => {
					for (const img of document.images) {
						if (!img.src.startsWith("data:image/webp;base64,") || img.naturalWidth !== 192 || img.naturalHeight !== 192)
							throw Error("illustration was not embedded");
					}
				});
			</script></body></html>`}
		report, err := builder.Audit(t.Context(), l, "static", src)
		if err != nil || len(report.Frames) != 4 || len(report.Errors) != 0 {
			t.Fatalf("illustration audit: %v %v", err, report.Errors)
		}
	})
	const root = "../../../extensions/skills/sprout-app-building/templates"
	templates, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range templates {
		if !dir.IsDir() {
			continue
		}
		name := dir.Name()
		t.Run(name, func(t *testing.T) {
			read := func(path string) string {
				b, err := os.ReadFile(filepath.Join(root, name, path))
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			kind := "dynamic"
			src := dynamicdata.Source{Title: "验收", HTML: read("index.html"), InitialState: []byte("{}")}
			if strings.HasPrefix(name, "static-") {
				kind = "static"
			} else {
				src.Program = read("server.js")
			}
			if state, err := os.ReadFile(filepath.Join(root, name, "state.json")); err == nil {
				src.InitialState = state
			} else if !os.IsNotExist(err) {
				t.Fatal(err)
			}
			report, err := builder.Audit(t.Context(), l, kind, src)
			if err != nil {
				t.Fatal(err)
			}
			if len(report.Frames) != 4 || len(report.Errors) > 0 || (kind == "dynamic" && len(report.Queries) == 0) {
				t.Errorf("audit %v queries %d", report.Errors, len(report.Queries))
			}
			for i, f := range report.Frames {
				if output := os.Getenv("SPROUT_TEST_AUDIT_DIR"); output != "" {
					if err := os.WriteFile(filepath.Join(output, fmt.Sprintf("%s-%d-%s.png", name, f.Width, f.Theme)), f.PNG, 0600); err != nil {
						t.Fatal(err)
					}
				}
				c, e := png.DecodeConfig(bytes.NewReader(f.PNG))
				f.PNG = nil
				if e != nil || c.Width != []int{390, 1280}[i/2] || c.Height != []int{844, 800}[i/2] || f.Theme != []string{"light", "dark"}[i%2] || len(f.Small)+len(f.Contrast)+len(f.Obscured)+len(f.Errors) > 0 || f.Blank || !f.Settled || f.Overflow != 0 {
					t.Errorf("%+v %v", f, e)
				}
			}
		})
	}
	// The same design system and theme must be visible to author scripts
	// before the first paint, both in audit and in the cached card preview.
	probe := appsdata.PreviewSource{HTML: `<!doctype html><html><head></head><body><main class="sp-page">内容</main><script>
    const style=document.querySelector('style[data-sprout-app]');
    if(style && style.textContent.length>10000 && document.documentElement.dataset.theme==='dark' &&
      getComputedStyle(document.documentElement).getPropertyValue('--primary').trim() &&
      getComputedStyle(document.querySelector('main')).paddingLeft==='20px'){
      document.body.style.background='rgb(12,123,45)';
    } else { throw Error('missing style or theme') }
    </script></body></html>`}
	for _, audit := range []bool{false, true} {
		f, err := l.renderApp(t.Context(), probe, "dark", appView{width: 640, height: 400, audit: audit})
		if err != nil || len(f.Errors) != 0 {
			t.Fatal(err, f.Errors)
		}
		img, err := png.Decode(bytes.NewReader(f.PNG))
		if err != nil {
			t.Fatal(err)
		}
		r, g, b, _ := img.At(320, 200).RGBA()
		if r/257 != 12 || g/257 != 123 || b/257 != 45 {
			t.Fatalf("theme probe failed: %d,%d,%d", r, g, b)
		}
	}
	for _, dynamic := range []bool{false, true} {
		bars := appsdata.PreviewSource{Dynamic: dynamic, Accent: "#dcc5f2", HTML: `<!doctype html><html><head></head><body>
        <div class="sp-page"><div style="position:fixed;top:0" id="bar">top</div>
        <div style="position:fixed;bottom:0" id="footer">bottom</div>
        <div class="sp-sheet" style="height:100vh">safe</div><div class="sp-toast">toast</div></div>
        <script>const s=getComputedStyle(document.documentElement);
          if(s.getPropertyValue('--sprout-accent').trim()!=='#9657d7'||s.getPropertyValue('--sprout-on-accent').trim()!=='#000')throw Error('accent');</script></body></html>`}
		for _, size := range [][3]int{{390, 844, 2}, {1280, 800, 1}, {1440, 900, 0}} {
			f, err := l.renderApp(t.Context(), bars, "dark", appView{width: size[0], height: size[1], audit: size[2] != 0})
			if err != nil || len(f.Errors) != 0 || len(f.Obscured) != size[2] || size[2] > 0 && !strings.Contains(f.Obscured[0], "bar fixed top") {
				t.Fatalf("dynamic=%v size=%v %v %v %v", dynamic, size, f.Obscured, f.Errors, err)
			}
		}
	}
	bad := appsdata.PreviewSource{HTML: `<!doctype html><html><head></head><body><div style="width:3000px;background:white;color:#eee">contrast</div><button style="width:20px;height:20px;min-width:0;min-height:0;padding:0">x</button><script>throw Error("audit-error")</script></body></html>`}
	f, err := l.renderApp(t.Context(), bad, "dark", appView{width: 390, height: 844, audit: true})
	if err != nil || f.Overflow == 0 || len(f.Small) == 0 || len(f.Contrast) == 0 || !strings.Contains(strings.Join(f.Errors, " "), "audit-error") {
		f.PNG = nil
		t.Fatalf("%+v %v", f, err)
	}
	f, err = l.renderApp(t.Context(), appsdata.PreviewSource{HTML: "<html><head></head><body></body></html>"}, "light", appView{width: 390, height: 844, audit: true})
	if err != nil || !f.Blank {
		t.Errorf("missing blank-page finding %v", err)
	}
}

// A sub-cent budget must be rejected before JSON serialization turns NaN
// into null, the explicit operation for clearing an existing budget.
func TestLedgerBudgetInput(t *testing.T) {
	exe := os.Getenv("SPROUT_TEST_CHROMIUM")
	if exe == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM for real rendering")
	}
	const dir = "../../../extensions/skills/sprout-app-building/templates/ledger/"
	page, err := os.ReadFile(dir + "index.html")
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(dir + "server.js")
	if err != nil {
		t.Fatal(err)
	}
	const probe = `<script>
		if (toCents("0.01") !== 1 || toCents("0.1") !== 10 || toCents("0.29") !== 29) throw Error("incorrect cents");
		document.getElementById("set-budget").click();
		document.getElementById("budget").value = "1.234";
		document.getElementById("budget-form").dispatchEvent(new Event("submit", {cancelable:true}));
		if (pending || document.getElementById("notice").hidden) throw Error("invalid budget submitted");
	</script>`
	l := New(Config{Executable: exe, ProfileDir: filepath.Join(t.TempDir(), "profiles")})
	src := dynamicdata.Source{Title: "记账", HTML: strings.Replace(string(page), "</body>", probe+"</body>", 1), Program: string(program), InitialState: []byte(`{"budgetCents":100}`)}
	report, err := builder.Audit(t.Context(), l, "dynamic", src)
	for _, f := range report.Frames {
		if len(f.Errors) > 0 {
			t.Fatalf("%d %s: %v", f.Width, f.Theme, f.Errors)
		}
	}
	if err != nil || len(report.Errors) > 0 {
		t.Fatal(err, report.Errors)
	}
}
