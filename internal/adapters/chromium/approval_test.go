package chromium

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestApprovalEvidenceVisualBindingAndMutation(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM")
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><title>News</title><style>body{margin:0}#sort{position:absolute;left:20px;top:20px;width:160px;height:40px}form{margin-top:120px}</style><button id="sort" class="news-sort" aria-label="排序" onclick="this.dataset.clicked='yes'">按时间排序</button><form role="search"><input type="search" name="q" placeholder="搜索新闻" aria-label="Search" value="PRIVATE_CURRENT_VALUE"><button>搜索</button></form><button id="delete" class="safe-search" aria-label="删除账号">删除账号</button><input type="password" value="PASSWORD_SECRET">`)
	}))
	defer site.Close()
	l := New(Config{Executable: executable})
	l.testHosts = map[string]string{"approval.test:80": strings.TrimPrefix(site.URL, "http://")}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	browser, err := l.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	e := browser.(*engine)
	page, err := e.Navigate(ctx, "http://approval.test/")
	if err != nil {
		t.Fatal(err)
	}
	ground := func(_ context.Context, img media.ModelImage, _ string) (b.Grounding, error) {
		return b.Grounding{Status: "ok", X: 100 * 1000 / (img.Width - 1), Y: 40 * 1000 / (img.Height - 1)}, nil
	}
	target, err := e.InspectAction(ctx, b.Action{Kind: "click", Look: "排序按钮", Ground: ground})
	if err != nil || target.Ref == "" || target.Signature == "" || target.Evidence.Classification != "review" || target.Evidence.Class != "news-sort" || target.PageTitle != "News" {
		t.Fatal(target, err)
	}
	var clicked string
	if err = e.evaluate(ctx, e.world, `document.querySelector('#sort').dataset.clicked||''`, &clicked); err != nil || clicked != "" {
		t.Fatal("inspection dispatched click", clicked, err)
	}
	approved := b.WithApprovedTarget(b.WithOrdinaryInput(ctx), b.ApprovedTarget{Signature: target.Signature, AllowReviewed: true})
	page, err = e.ActTarget(approved, b.Action{Kind: "click", Ref: target.Ref})
	if err != nil {
		t.Fatal("reviewed visual click", err)
	}
	if err = e.evaluate(ctx, e.world, `document.querySelector('#sort').dataset.clicked||''`, &clicked); err != nil || clicked != "yes" {
		t.Fatal(clicked, err)
	}
	search, err := e.InspectAction(ctx, b.Action{Kind: "type", Ref: refNamed(t, page, "Search")})
	if err != nil || search.Evidence.Classification != "ordinary" || search.Evidence.InputType != "search" || search.Evidence.FormMethod != "get" {
		t.Fatal(search, err)
	}
	raw, _ := json.Marshal(search)
	if strings.Contains(string(raw), "PRIVATE_CURRENT_VALUE") || strings.Contains(string(raw), "PASSWORD_SECRET") {
		t.Fatal("input values leaked")
	}
	deleted, err := e.InspectAction(ctx, b.Action{Kind: "click", Ref: refNamed(t, page, "删除账号")})
	if err != nil || deleted.Evidence.Classification != "sensitive" {
		t.Fatal("class name granted a destructive control", deleted, err)
	}
	sort, err := e.InspectAction(ctx, b.Action{Kind: "click", Ref: refNamed(t, page, "排序")})
	if err != nil {
		t.Fatal(err)
	}
	var ignored any
	if err = e.evaluate(ctx, e.world, `document.querySelector('#sort').textContent='购买';document.querySelector('#sort').setAttribute('aria-label','购买');delete document.querySelector('#sort').dataset.clicked`, &ignored); err != nil {
		t.Fatal(err)
	}
	approved = b.WithApprovedTarget(b.WithOrdinaryInput(ctx), b.ApprovedTarget{Signature: sort.Signature, AllowReviewed: true})
	if _, err = e.Click(approved, sort.Ref); !errors.Is(err, b.ErrBlocked) {
		t.Fatal("mutated operation reused approval", err)
	}
	if err = e.evaluate(ctx, e.world, `document.querySelector('#sort').dataset.clicked||''`, &clicked); err != nil || clicked != "" {
		t.Fatal("mutated control clicked", clicked, err)
	}
}

func TestSearchEnterApprovalAndExecutionRecheck(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM")
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<!doctype html><form role="search" action="/search"><input type="search" name="q" aria-label="Search" value="news"><button>搜索</button></form>`)
	}))
	defer site.Close()
	l := New(Config{Executable: executable})
	l.testHosts = map[string]string{"approval.test:80": strings.TrimPrefix(site.URL, "http://")}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	instance, err := l.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	e := instance.(*engine)
	page, err := e.Navigate(ctx, "http://approval.test/")
	if err != nil {
		t.Fatal(err)
	}
	step := b.Step{Kind: "press", Key: "Enter", Ref: refNamed(t, page, "Search")}
	target, err := e.InspectAction(ctx, b.Action{Kind: "press", Ref: step.Ref, Step: &step})
	if err != nil || target.Evidence.Classification != "ordinary" {
		t.Fatal(target, err)
	}
	modified := step
	modified.Modifiers = []string{"Control"}
	other, err := e.InspectAction(ctx, b.Action{Kind: "press", Ref: step.Ref, Step: &modified})
	if err != nil || other.Evidence.Classification == "ordinary" {
		t.Fatal("modified enter ordinary", other, err)
	}
	approved := b.WithApprovedTarget(b.WithOrdinaryInput(ctx), b.ApprovedTarget{Signature: target.Signature})
	page, err = e.ExecuteStep(approved, step, nil)
	if err != nil || !strings.Contains(page.URL, "/search?q=news") {
		t.Fatal("search enter", page.URL, err)
	}
	step.Ref = refNamed(t, page, "Search")
	target, err = e.InspectAction(ctx, b.Action{Kind: "press", Ref: step.Ref, Step: &step})
	if err != nil {
		t.Fatal(err)
	}
	var ignored any
	if err = e.evaluate(ctx, e.world, `document.querySelector('form').method='post'`, &ignored); err != nil {
		t.Fatal(err)
	}
	approved = b.WithApprovedTarget(b.WithOrdinaryInput(ctx), b.ApprovedTarget{Signature: target.Signature})
	if _, err = e.ExecuteStep(approved, step, nil); !errors.Is(err, b.ErrBlocked) {
		t.Fatal("changed form dispatched", err)
	}
}

func TestSearchSubmitWaitsForReadableDocument(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM")
	}
	var requests atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" {
			w.WriteHeader(204)
			return
		}
		n := requests.Add(1)
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Cache-Control", "no-store")
		if n > 1 {
			// Headers arrive after the old click delay. Only the end of the
			// streamed document contains the search controls.
			time.Sleep(180 * time.Millisecond)
			fmt.Fprint(w, "<!doctype html>")
			w.(http.Flusher).Flush()
			time.Sleep(60 * time.Millisecond)
		}
		fmt.Fprintf(w, `<title>Visit %d</title><form role="search" action="/search"><input type="search" name="q" aria-label="Query" value="news"><button>Search</button></form>`, n)
	}))
	defer site.Close()
	l := New(Config{Executable: executable})
	l.testHosts = map[string]string{"submit.test:80": strings.TrimPrefix(site.URL, "http://")}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	instance, err := l.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	e := instance.(*engine)
	if err = e.SetApprovedOrigin(ctx, "http://submit.test"); err != nil {
		t.Fatal(err)
	}
	// Neither URL changes nor network idle identify a new document.
	page, err := e.Navigate(ctx, "http://submit.test/search?q=news")
	if err != nil {
		t.Fatal(err)
	}
	for i, step := range []b.Step{{Kind: "click"}, {Kind: "press", Key: "Enter"}} {
		name := "Search"
		if step.Kind == "press" {
			name = "Query"
		}
		step.Ref = refNamed(t, page, name)
		target, err := e.InspectAction(ctx, b.Action{Kind: step.Kind, Ref: step.Ref, Step: &step})
		if err != nil || target.Evidence.Classification != "ordinary" {
			t.Fatal(target, err)
		}
		approved := b.WithApprovedTarget(b.WithOrdinaryInput(ctx), b.ApprovedTarget{Signature: target.Signature})
		page, err = e.ExecuteStep(approved, step, nil)
		if err != nil || page.Title != fmt.Sprintf("Visit %d", i+2) || requests.Load() != int32(i+2) {
			t.Fatalf("%s: title %q, requests %d, err %v", step.Kind, page.Title, requests.Load(), err)
		}
		if _, err := e.InspectAction(ctx, b.Action{Kind: "type", Ref: refNamed(t, page, "Query")}); err != nil {
			t.Fatal("new document reference", err)
		}
	}
}

func TestInputObservationFailureKeepsNavigationAndWriteDistinct(t *testing.T) {
	nav := &b.NavigationApproval{Origin: "https://other.example"}
	for _, reviewed := range []bool{false, true} {
		ctx := b.WithApprovedTarget(b.WithOrdinaryInput(t.Context()), b.ApprovedTarget{Signature: "host-bound", AllowReviewed: reviewed})
		if errors.Is(inputObservationError(ctx, nav), b.ErrOutcomeUnknown) != reviewed {
			t.Fatal("navigation outcome", reviewed)
		}
		if !errors.Is(inputObservationError(ctx, context.DeadlineExceeded), b.ErrOutcomeUnknown) {
			t.Fatal("transport outcome erased")
		}
	}
}
