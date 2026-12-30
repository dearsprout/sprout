package apps

import (
	"strings"
	"testing"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
)

func TestStaticShellStylesAndHashesAfterVerification(t *testing.T) {
	const script = "document.title='ok'"
	const doc = `<!doctype html><html lang="zh-CN"><head></head><body><script>` + script + `</script></body></html>`
	page, err := BuildStaticHTML(t.Context(), "test", "测试", doc)
	if err != nil {
		t.Fatal(err)
	}
	inner, policy := StaticPagePreviewPolicy(page, true, "relay", "")
	if !strings.Contains(inner, appsdata.StyleTag()) || !strings.Contains(inner, "dataset.theme") || !strings.Contains(policy, hashSource(script)) || !strings.Contains(policy, hashSource("relay")) || strings.Contains(policy, "script-src 'unsafe-inline'") || !strings.Contains(policy, "frame-ancestors 'self'") {
		t.Fatal(policy)
	}
	if string(page.Files["index.html"]) != doc || !page.Verify("test", page.Publication.Version) {
		t.Fatal("mutated publication")
	}
	for _, bad := range []string{`<script src="remote.js"></script>`, `<script type="module">42</script>`, `<script>const = 0</script>`} {
		if _, err := BuildStaticHTML(t.Context(), "test", "测试", doc+bad); err == nil {
			t.Fatal(bad)
		}
	}
	page.Publication.Resources = append(page.Publication.Resources, page.Publication.Resources[0])
	if page.Verify("test", page.Publication.Version) {
		t.Fatal("accepted extra resource")
	}
}
