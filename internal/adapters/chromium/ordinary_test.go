package chromium

import (
	"context"
	"errors"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestOrdinarySearchRechecksLiveDOM(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM")
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<form role="search"><input name="q" aria-label="Search"><button>Search now</button></form><form method="post"><input name="q" aria-label="Write"></form>`))
	}))
	defer site.Close()
	launcher := New(Config{Executable: executable})
	launcher.testHosts = map[string]string{"ordinary.test:80": strings.TrimPrefix(site.URL, "http://")}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	b, err := launcher.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	e := b.(*engine)
	page, err := e.Navigate(ctx, "http://ordinary.test/")
	if err != nil {
		t.Fatal(err)
	}
	ref := func(p contract.Page, name string) string {
		t.Helper()
		for _, el := range p.Elements {
			if el.Name == name {
				return el.Ref
			}
		}
		t.Fatalf("missing %s: %+v", name, p.Elements)
		return ""
	}
	search := ref(page, "Search")
	for i := 0; i < 2; i++ {
		ok, err := ordinaryActionForTest(e, ctx, "type", search)
		if err != nil || !ok {
			t.Fatalf("search classification: %v %v", ok, err)
		}
	}
	ok, err := ordinaryActionForTest(e, ctx, "type", ref(page, "Write"))
	if err != nil || ok {
		t.Fatalf("POST permitted: %v %v", ok, err)
	}
	page, err = e.Type(contract.WithOrdinaryInput(ctx), search, "hello")
	if err != nil {
		t.Fatal(err)
	}
	search = ref(page, "Search")
	var result any
	if err = e.evaluate(ctx, e.world, `document.querySelector('form').method='post'`, &result); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Type(contract.WithOrdinaryInput(ctx), search, "should not write"); !errors.Is(err, contract.ErrBlocked) {
		t.Fatalf("changed DOM bypassed approval: %v", err)
	}
	var value string
	if err = e.evaluate(ctx, e.world, `document.querySelector('input').value`, &value); err != nil {
		t.Fatal(err)
	}
	if value != "hello" {
		t.Fatalf("blocked input applied: %q", value)
	}
}

func ordinaryActionForTest(e *engine, ctx context.Context, kind, ref string) (bool, error) {
	target, err := e.InspectAction(ctx, contract.Action{Kind: kind, Ref: ref})
	return target.Evidence.Classification == "ordinary", err
}
