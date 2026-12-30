package chromium

import (
	"context"
	"errors"
	"fmt"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestClickWrappedLinkUsesVisibleFragment(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM")
	}
	var visited atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/destination" {
			visited.Add(1)
			fmt.Fprint(w, "<title>Verified destination</title>")
			return
		}
		fmt.Fprint(w, `<!doctype html><style>body{margin:8px}div{width:180px;font:16px monospace;line-height:40px}a{overflow-wrap:anywhere}#cover{position:fixed;inset:0;z-index:10;background:white}</style><div><a href="/destination">ABCDEFGHIJKLMNOPQRSTUVWXYZ123456</a></div>`)
		fmt.Fprint(w, `<header style="opacity:0"><a href="/destination">Hidden desktop navigation</a></header>`)
		if r.URL.Path == "/covered" {
			fmt.Fprint(w, `<aside id="cover">Overlay</aside>`)
		}
	}))
	defer site.Close()
	l := New(Config{Executable: executable})
	l.testHosts = map[string]string{"fragment.test:80": strings.TrimPrefix(site.URL, "http://")}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	b, err := l.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	e := b.(*engine)
	page, err := e.Navigate(ctx, "http://fragment.test/")
	if err != nil {
		t.Fatal(err)
	}
	for _, element := range page.Elements {
		if element.Name == "Hidden desktop navigation" {
			t.Fatal("invisible responsive navigation exposed as an actionable target")
		}
	}
	var gap bool
	if err = e.evaluate(ctx, e.world, `(()=>{const a=document.querySelector('a'),r=a.getBoundingClientRect(),h=document.elementFromPoint(r.x+r.width/2,r.y+r.height/2);return a.getClientRects().length>1&&h!==a&&!a.contains(h)})()`, &gap); err != nil || !gap {
		t.Fatalf("fixture must reproduce bounding-center gap: %v %v", gap, err)
	}
	old := refNamed(t, page, "ABCDEFGHIJKLMNOPQRSTUVWXYZ123456")
	page, err = e.Click(ctx, old)
	if err != nil || page.Title != "Verified destination" || visited.Load() != 1 {
		t.Fatalf("wrapped click: %s %v visits=%d", page.Title, err, visited.Load())
	}
	if _, err = e.Click(ctx, old); !errors.Is(err, contract.ErrStale) {
		t.Fatalf("old document reference accepted: %v", err)
	}
	page, err = e.Navigate(ctx, "http://fragment.test/covered")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Click(ctx, refNamed(t, page, "ABCDEFGHIJKLMNOPQRSTUVWXYZ123456")); !errors.Is(err, contract.ErrCovered) {
		t.Fatalf("occluded link accepted: %v", err)
	}
	if visited.Load() != 1 {
		t.Fatal("overlay bypassed")
	}
}
