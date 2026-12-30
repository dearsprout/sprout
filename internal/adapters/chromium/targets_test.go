package chromium

import (
	"context"
	"errors"
	"fmt"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestReferenceAndVisualTargeting(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM")
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><style>body{margin:0}#hidden{position:absolute;width:0;height:0;padding:0;border:0}label{position:absolute;left:40px;top:40px;width:120px;height:40px;background:lightblue}#visual{position:absolute;left:220px;top:40px;width:120px;height:40px;background:lightgreen}#field{position:absolute;left:40px;top:140px;width:180px;height:40px}#privacy{position:absolute;left:300px;top:140px}#scope{position:absolute;left:500px;top:40px}</style><input type=checkbox id=hidden aria-label="Native toggle"><label for=hidden>Toggle</label><div id=visual onclick="this.dataset.clicked='yes'">Visual action</div><input id=field aria-label="Text field"><button id=scope>Other container</button><input id=privacy type=password value="secret value">`)
	}))
	defer site.Close()
	l := New(Config{Executable: executable})
	l.testHosts = map[string]string{"targets.test:80": strings.TrimPrefix(site.URL, "http://")}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	b, err := l.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	e := b.(*engine)
	nav := func() contract.Page {
		t.Helper()
		p, err := e.Navigate(ctx, "http://targets.test/")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	eval := func(js string, out any) {
		t.Helper()
		if err := e.evaluate(ctx, e.world, js, out); err != nil {
			t.Fatal(err)
		}
	}
	groundCalls := 0
	point := func(cssX, cssY int) contract.Grounder {
		return func(_ context.Context, img media.ModelImage, _ string) (contract.Grounding, error) {
			groundCalls++
			if !media.ValidModelImage(img, img.Data) {
				t.Fatal("invalid model screenshot")
			}
			return contract.Grounding{Status: "ok", X: cssX * 1000 / (img.Width - 1), Y: cssY * 1000 / (img.Height - 1)}, nil
		}
	}
	p := nav()
	_, err = e.ActTarget(ctx, contract.Action{Kind: "click", Ref: refNamed(t, p, "Native toggle"), Look: "Toggle", Ground: point(100, 60)})
	if err != nil || groundCalls != 0 {
		t.Fatalf("native label/ref priority: %v, grounds=%d", err, groundCalls)
	}
	var checked bool
	eval(`document.querySelector('#hidden').checked`, &checked)
	if !checked {
		t.Fatal("native label did not activate control")
	}
	p = nav()
	var ignored any
	eval(`document.querySelector('#hidden').style.opacity='0'`, &ignored)
	p, err = e.Inspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Click(ctx, refNamed(t, p, "Native toggle")); err != nil {
		t.Fatalf("transparent native control with visible label: %v", err)
	}
	p = nav()
	eval(`(()=>{const x=document.createElement('div');x.style='position:fixed;inset:0;background:red;z-index:100';document.body.append(x);return true})()`, &ignored)
	_, err = e.ActTarget(ctx, contract.Action{Kind: "click", Ref: refNamed(t, p, "Native toggle"), Look: "Toggle", Ground: point(100, 60)})
	if !errors.Is(err, contract.ErrCovered) || groundCalls != 0 {
		t.Fatalf("covered ref must not ground: %v", err)
	}
	nav()
	_, err = e.ActTarget(ctx, contract.Action{Kind: "click", Look: "green Visual action", Ground: point(260, 60)})
	if err != nil {
		t.Fatalf("visual click: %v", err)
	}
	var clicked string
	eval(`document.querySelector('#visual').dataset.clicked||''`, &clicked)
	if clicked != "yes" {
		t.Fatal("visual pointer not dispatched")
	}
	nav()
	_, err = e.ActTarget(ctx, contract.Action{Kind: "type", Look: "Text field", Text: "visual input", Ground: point(120, 160)})
	if err != nil {
		t.Fatalf("visual type: %v", err)
	}
	var value string
	eval(`document.querySelector('#field').value`, &value)
	if value != "visual input" {
		t.Fatal(value)
	}
	p = nav()
	old := refNamed(t, p, "Native toggle")
	e.ResetReferences()
	_, err = e.ActTarget(ctx, contract.Action{Kind: "click", Ref: old, Look: "Toggle", Ground: point(100, 60)})
	if err != nil {
		t.Fatalf("missing ref visual fallback: %v", err)
	}
	nav()
	calls := groundCalls
	_, err = e.ActTarget(contract.WithOrdinaryInput(ctx), contract.Action{Kind: "click", Look: "green", Ground: point(260, 60)})
	if !errors.Is(err, contract.ErrBlocked) || groundCalls != calls {
		t.Fatalf("ordinary approval escalated to look: %v", err)
	}
	p = nav()
	_, err = e.ActTarget(ctx, contract.Action{Kind: "click", Within: refNamed(t, p, "Other container"), Look: "green", Ground: point(260, 60)})
	if !errors.Is(err, contract.ErrNotVisible) {
		t.Fatalf("outside scope: %v", err)
	}
	nav()
	_, err = e.ActTarget(ctx, contract.Action{Kind: "click", Look: "green", Ground: func(ctx context.Context, img media.ModelImage, s string) (contract.Grounding, error) {
		eval(`document.querySelector('#visual').outerHTML='<div id="visual" onclick="this.dataset.clicked=\'yes\'">Visual action</div>'`, &ignored)
		return point(260, 60)(ctx, img, s)
	}})
	if !errors.Is(err, contract.ErrMoving) {
		t.Fatalf("identical DOM replacement accepted: %v", err)
	}
	eval(`document.querySelector('#visual').dataset.clicked||''`, &clicked)
	if clicked != "" {
		t.Fatal("changed target clicked")
	}
	nav()
	_, err = e.ActTarget(ctx, contract.Action{Kind: "click", Look: "green", Ground: func(context.Context, media.ModelImage, string) (contract.Grounding, error) {
		return contract.Grounding{Status: "ambiguous"}, nil
	}})
	if !errors.Is(err, contract.ErrAmbiguous) {
		t.Fatalf("ambiguous: %v", err)
	}
	nav()
	img, err := e.ObservationImage(ctx)
	if err != nil || !media.ValidModelImage(img, img.Data) {
		t.Fatalf("observation image: %v", err)
	}
	var mask bool
	eval(`!!globalThis.sproutCaptureMask`, &mask)
	if mask {
		t.Fatal("capture masking left behind")
	}
}
