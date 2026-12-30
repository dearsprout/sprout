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

func TestChromiumTabsAndPublicResources(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM")
	}
	var otherHits, headlessRequests atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "other.test" {
			otherHits.Add(1)
		}
		if strings.Contains(r.UserAgent(), "HeadlessChrome") {
			headlessRequests.Add(1)
		}
		if r.URL.Path == "/style.css" {
			w.Header().Set("Content-Type", "text/css")
			fmt.Fprint(w, "body{background:rgb(12, 34, 56)}")
			return
		}
		if r.URL.Path == "/script.js" {
			w.Header().Set("Content-Type", "application/javascript")
			fmt.Fprint(w, "document.title='Resources loaded'")
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<title>Fixture</title><link rel="stylesheet" href="http://cdn.test/style.css"><script src="http://cdn.test/script.js"></script><p>Ready</p><a href="/next" target="_blank">Popup</a><a href="http://other.test/" target="_blank">Other popup</a><a href="http://other.test/">Other site</a><input aria-label="Text"/>`)
	}))
	defer fixture.Close()
	l := New(Config{Executable: executable})
	endpoint := strings.TrimPrefix(fixture.URL, "http://")
	l.testHosts = map[string]string{"site.test:80": endpoint, "cdn.test:80": endpoint, "other.test:80": endpoint}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	e, err := l.launch(ctx, newProxyScope())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err = e.SetApprovedOrigin(ctx, "http://site.test"); err != nil {
		t.Fatal(err)
	}
	page, err := e.Navigate(ctx, "http://site.test/")
	if err != nil {
		t.Fatal(err)
	}
	var computed struct {
		BG    string `json:"bg"`
		Title string `json:"title"`
	}
	if err = e.evaluate(ctx, e.world, `({bg:getComputedStyle(document.body).backgroundColor,title:document.title})`, &computed); err != nil || computed.BG != "rgb(12, 34, 56)" || computed.Title != "Resources loaded" {
		t.Fatalf("resources: %+v %v", computed, err)
	}
	first, _ := e.Tabs(ctx)
	if len(first) != 1 {
		t.Fatal(first)
	}
	page, err = e.Click(ctx, refNamed(t, page, "Popup"))
	if err != nil {
		t.Fatal(err)
	}
	tabs, _ := e.Tabs(ctx)
	if len(tabs) != 2 || !strings.HasSuffix(page.URL, "/next") {
		e.documents.mu.Lock()
		for id, p := range e.documents.pages {
			t.Logf("tab %s %+v child %+v", id, p, e.documents.children[p.session])
		}
		t.Logf("pending %+v", e.documents.pending)
		e.documents.mu.Unlock()
		t.Fatalf("popup not activated %+v %+v", tabs, page)
	}
	page, err = e.SwitchTab(ctx, first[0].ID, "http://site.test")
	if err != nil {
		t.Fatal(err)
	}
	beforeHits := otherHits.Load()
	if _, err = e.Click(ctx, refNamed(t, page, "Other popup")); err != nil {
		t.Fatal(err)
	}
	if otherHits.Load() != beforeHits {
		t.Fatal("unapproved popup reached another origin")
	}
	all, _ := e.Tabs(ctx)
	for _, tab := range all {
		if !tab.Active && !strings.HasPrefix(tab.URL, "http://site.test") {
			if _, err = e.CloseTab(ctx, tab.ID); err != nil {
				t.Fatal(err)
			}
		}
	}

	page, err = e.NewTab(ctx, "http://other.test/", "http://other.test")
	if err != nil {
		t.Fatal(err)
	}
	if err = e.SetApprovedOrigin(ctx, "http://other.test"); err != nil {
		t.Fatalf("new-tab origin was not committed: %v", err)
	}
	if !strings.HasPrefix(page.URL, "http://other.test/") {
		t.Fatal(page.URL)
	}
	if _, err = e.SwitchTab(ctx, first[0].ID, "http://other.test"); !errors.Is(err, contract.ErrBlocked) {
		t.Fatalf("switch without correct grant %v", err)
	}
	page, err = e.SwitchTab(ctx, first[0].ID, "http://site.test")
	if err != nil {
		t.Fatal(err)
	}
	if err = e.SetApprovedOrigin(ctx, "http://site.test"); err != nil {
		t.Fatalf("switched-tab origin was not committed: %v", err)
	}
	if _, err = e.Navigate(ctx, "http://other.test/"); !errors.Is(err, contract.ErrBlocked) {
		t.Fatalf("cross-origin document permitted: %v", err)
	}
	tabs, _ = e.Tabs(ctx)
	var last string
	for _, tab := range tabs {
		if !tab.Active {
			last = tab.ID
		}
	}
	if _, err = e.CloseTab(ctx, last); err != nil {
		t.Fatal(err)
	}
	tabs, _ = e.Tabs(ctx)
	if len(tabs) != 2 {
		t.Fatal(tabs)
	}
	if headlessRequests.Load() != 0 {
		t.Fatal("popup request UA was not configured before navigation")
	}
	if _, err = e.NewTab(ctx, "", ""); err != nil {
		t.Fatalf("manual blank tab: %v", err)
	}
	if _, err = e.NewTab(ctx, "http://127.0.0.1/", ""); err == nil {
		t.Fatal("private destination allowed")
	}
}
