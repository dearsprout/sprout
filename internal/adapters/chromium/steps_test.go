package chromium

import (
	"context"
	"errors"
	"fmt"
	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestStepsAndStableReferences(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM")
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><input aria-label="Name" value="old"><input type=checkbox aria-label="Check"><select aria-label="Choice"><option value=a>A</option><option value=b>B</option></select><button onclick="document.querySelector('#result').textContent='Done'">Apply</button><div id=result>Waiting</div><div style="height:3000px">Long page</div>`)
	}))
	defer site.Close()
	l := New(Config{Executable: executable})
	l.testHosts = map[string]string{"steps.test:80": strings.TrimPrefix(site.URL, "http://")}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	browser, err := l.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	e := browser.(*engine)
	if err = e.SetApprovedOrigin(ctx, "http://steps.test"); err != nil {
		t.Fatal(err)
	}
	p, err := e.Navigate(ctx, "http://steps.test/")
	if err != nil {
		t.Fatal(err)
	}
	refs := map[string]string{}
	for _, el := range p.Elements {
		refs[el.Name] = el.Ref
	}
	checked := true
	for _, s := range []b.Step{{Kind: "fill", Ref: refs["Name"], Text: "new"}, {Kind: "fill", Ref: refs["Name"], Text: " text", Mode: "append"}, {Kind: "set_checked", Ref: refs["Check"], Checked: &checked}, {Kind: "select", Ref: refs["Choice"], Value: "b"}, {Kind: "click", Ref: refs["Apply"]}, {Kind: "wait", Text: "Done", Condition: "visible", TimeoutMS: 500}} {
		if _, err = e.ExecuteStep(ctx, s, nil); err != nil {
			t.Fatalf("%s: %v", s.Kind, err)
		}
	}
	detail, err := e.Observe(ctx, b.Observation{View: "element", Ref: refs["Name"], Fields: []string{"value"}})
	if err != nil || detail.Details["value"] != "new text" {
		t.Fatal(detail, err)
	}
	if _, err = e.ExecuteStep(ctx, b.Step{Kind: "fill", Ref: refs["Name"], Text: "", Entry: "typing"}, nil); err != nil {
		t.Fatal(err)
	}
	detail, err = e.Observe(ctx, b.Observation{View: "element", Ref: refs["Name"], Fields: []string{"value"}})
	if err != nil || detail.Details["value"] != "" {
		t.Fatal("clear", detail, err)
	}
	if _, err = e.ExecuteStep(ctx, b.Step{Kind: "wait", Text: "Never", Condition: "visible", TimeoutMS: 100}, nil); !errors.Is(err, b.ErrConditionNotMet) {
		t.Fatal(err)
	}
	if _, err = e.ExecuteStep(ctx, b.Step{Kind: "scroll", Direction: "down", Pages: 1}, nil); err != nil {
		t.Fatal(err)
	}
	var y float64
	if err = e.evaluate(ctx, e.world, "scrollY", &y); err != nil || y <= 0 {
		t.Fatal("scroll", y, err)
	}
	if _, err = e.ExecuteStep(ctx, b.Step{Kind: "press", Key: "v", Modifiers: []string{"Meta"}}, nil); !errors.Is(err, b.ErrInvalid) {
		t.Fatal("clipboard shortcut", err)
	}
}
