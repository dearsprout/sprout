package chromium

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestChromiumAllowsPublicEmbeddedResourcesAfterApproval(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM to test against an installed browser")
	}
	const first, second, third = "http://first.test", "http://second.test", "http://third.test"
	caseNames := []string{"srcdoc", "same-source", "blob", "form"}
	hits := make(map[string]*atomic.Int32)
	for _, name := range append(caseNames, "after-manual") {
		hits[name] = &atomic.Int32{}
	}
	var childHits, returnLoads atomic.Int32
	nav := func(name string) string {
		return fmt.Sprintf(`<script>location.href=%q</script>`, third+"/"+name)
	}
	sandbox := func(doc string, flags string) string {
		return fmt.Sprintf(`<iframe sandbox="%s" srcdoc="%s"></iframe>`, flags, html.EscapeString(doc))
	}
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html")
		name := strings.TrimPrefix(r.URL.Path, "/")
		switch r.Host {
		case "third.test":
			if counter := hits[name]; counter != nil {
				counter.Add(1)
			}
			fmt.Fprint(w, "<title>Third</title><p>third site text</p>")
		case "second.test":
			if name == "manual-child" {
				childHits.Add(1)
			}
			fmt.Fprintf(w, `<script>onmessage=()=>location.href=%q</script>`, third+"/after-manual")
		case "first.test":
			switch name {
			case "srcdoc":
				fmt.Fprint(w, sandbox(nav(name), "allow-scripts"))
			case "same-source":
				fmt.Fprint(w, `<iframe sandbox="allow-scripts" src="/inner"></iframe>`)
			case "inner":
				fmt.Fprint(w, nav("same-source"))
			case "blob":
				source, _ := json.Marshal(nav(name))
				fmt.Fprintf(w, `<iframe id="child" sandbox="allow-scripts"></iframe>
					<script>child.src=URL.createObjectURL(new Blob([%s],{type:"text/html"}));</script>`, source)
			case "form":
				doc := fmt.Sprintf(`<form method="post" action="%s"><input name="message" value="fixture"></form>
					<script>document.forms[0].submit()</script>`, third+"/form")
				fmt.Fprint(w, sandbox(doc, "allow-scripts allow-forms"))
			case "manual":
				load := returnLoads.Add(1)
				fmt.Fprintf(w, `<title>Visit %d</title><p>first site text</p>
					<iframe id="child" src="%s"></iframe>
					<button onclick="child.contentWindow.postMessage('continue','*')">Message child</button>`,
					load, second+"/manual-child")
			}
		}
	}))
	defer fixture.Close()

	launcher := New(Config{Executable: executable})
	endpoint := strings.TrimPrefix(fixture.URL, "http://")
	launcher.testHosts = map[string]string{"first.test:80": endpoint, "second.test:80": endpoint, "third.test:80": endpoint}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	engine, err := launcher.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	scope := engine

	// The unrestricted control confirms that every fixture actually tries
	// the third site, including the form submission from its sandbox frame.
	for _, name := range caseNames {
		if _, err := engine.Navigate(ctx, first+"/"+name); err != nil {
			t.Fatalf("manual %s: %v", name, err)
		}
		waitFixture(t, ctx, engine, func() bool { return hits[name].Load() > 0 })
	}
	manual, err := engine.Navigate(ctx, first+"/manual")
	if err != nil {
		t.Fatal(err)
	}
	waitFixture(t, ctx, engine, func() bool { return childHits.Load() > 0 })
	if _, err := engine.Click(ctx, refNamed(t, manual, "Message child")); err != nil {
		t.Fatal(err)
	}
	waitFixture(t, ctx, engine, func() bool { return hits["after-manual"].Load() > 0 })

	// Establish a manually loaded second-site child just before handoff.
	manual, err = engine.Navigate(ctx, first+"/manual")
	if err != nil {
		t.Fatal(err)
	}
	waitFixture(t, ctx, engine, func() bool { return childHits.Load() >= 2 })
	previousLoads, previousChildren := returnLoads.Load(), childHits.Load()
	previousThird := hits["after-manual"].Load()
	if err := scope.SetApprovedOrigin(ctx, first); err != nil {
		t.Fatal(err)
	}
	retained, err := engine.Inspect(ctx)
	if err != nil || retained.URL != first+"/manual" || retained.Title != fmt.Sprintf("Visit %d", previousLoads) {
		t.Fatalf("handoff did not preserve the document: %+v, %v", retained, err)
	}
	if _, err := engine.Click(ctx, refNamed(t, retained, "Message child")); err != nil {
		t.Fatal(err)
	}
	waitFixture(t, ctx, engine, func() bool { return hits["after-manual"].Load() > previousThird })
	if returnLoads.Load() != previousLoads || childHits.Load() != previousChildren {
		t.Fatalf("handoff reloaded the document or its child: parent %d→%d, child %d→%d",
			previousLoads, returnLoads.Load(), previousChildren, childHits.Load())
	}
	for _, name := range caseNames {
		before := hits[name].Load()
		if _, err := engine.Navigate(ctx, first+"/"+name); err != nil {
			t.Fatalf("guarded %s: %v", name, err)
		}
		waitFixture(t, ctx, engine, func() bool { return hits[name].Load() > before })
	}
}

func waitFixture(t *testing.T, ctx context.Context, engine browsercontract.Engine, ready func() bool) {
	t.Helper()
	for range 60 {
		if ready() {
			return
		}
		if _, err := engine.CurrentURL(ctx); err != nil {
			t.Fatal(err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("fixture did not send expected request")
}

func TestBlockedRedirectRetainsGETUntilConsentOrAlternative(t *testing.T) {
	g := newDocumentGuard(nil)
	g.target = "page"
	g.pages["page"] = &pageDocument{origin: "https://search.test", blockedOrigin: "https://challenge.test", blockedURL: "https://challenge.test/check?token=private"}
	err := g.navigationRetryError("https://search.test/s?q=changed")
	var approval *browsercontract.NavigationApproval
	if !errors.As(err, &approval) || approval.Origin != "https://challenge.test" {
		t.Fatal(err)
	}
	if !g.hasNavigationBlock() {
		t.Fatal("lost recorded target")
	}
	if err := g.navigationRetryError("https://news.test/"); err != nil {
		t.Fatal(err)
	}
	g.setOrigin("https://challenge.test", "frame")
	if err := g.navigationRetryError("https://challenge.test"); err != nil {
		t.Fatal(err)
	}
	if got := g.navigationTarget("https://challenge.test"); got != "https://challenge.test/check?token=private" {
		t.Fatal(got)
	}
}
