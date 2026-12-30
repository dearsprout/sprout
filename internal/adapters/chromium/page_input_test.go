package chromium

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

func TestInputObservesDelayedEffects(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM")
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/":
			fmt.Fprint(w, `<!doctype html><title>Original</title>
				<button style="width:120px;height:40px" onclick="update()">Update</button>
				<input aria-label="Query" onkeydown="if(event.key==='Enter') update()">
				<button onclick="setTimeout(()=>location.href='/next',50)">Navigate</button>
				<button onclick="setTimeout(()=>window.open('/popup'),50)">Popup</button>
				<p id="status">Waiting</p>
				<script>
					let calls = 0;
					function update() {
						calls++;
						setTimeout(()=>document.getElementById('status').textContent='Updated '+calls,50);
					}
				</script>`)
		case "/next":
			// The input window can detect the start, but only the navigation
			// wait can observe the destination after this slow response.
			time.Sleep(180 * time.Millisecond)
			fmt.Fprint(w, "<p>Destination loaded</p>")
		case "/popup":
			fmt.Fprint(w, "<p>Popup loaded</p>")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer site.Close()
	const origin = "http://delayed.test"
	launcher := New(Config{Executable: executable})
	launcher.testHosts = map[string]string{"delayed.test:80": strings.TrimPrefix(site.URL, "http://")}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	instance, err := launcher.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	e := instance.(*engine)
	for _, tc := range []struct {
		name, target, path, text string
	}{
		{"manual", "", "/", "Updated 1"},
		{"click", "Update", "/", "Updated 1"},
		{"enter", "Query", "/", "Updated 1"},
		{"navigation", "Navigate", "/next", "Destination loaded"},
		{"popup", "Popup", "/popup", "Popup loaded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			approved := origin
			if tc.name == "manual" {
				approved = ""
			}
			if err := e.SetApprovedOrigin(ctx, approved); err != nil {
				t.Fatal(err)
			}
			page, err := e.Navigate(ctx, origin+"/")
			if err != nil {
				t.Fatal(err)
			}
			var frame b.ManualFrame
			if tc.name == "manual" {
				frame, err = e.CaptureManualFrame(ctx)
				if err != nil {
					t.Fatal(err)
				}
			}
			start := time.Now()
			switch tc.name {
			case "manual":
				page, err = e.ApplyManualInput(ctx, frame, b.ManualInput{Kind: "pointer_click", X: 40, Y: 25})
			case "enter":
				page, err = e.ExecuteStep(ctx, b.Step{Kind: "press", Key: "Enter", Ref: refNamed(t, page, tc.target)}, nil)
			default:
				page, err = e.Click(ctx, refNamed(t, page, tc.target))
			}
			t.Logf("input returned after %s", time.Since(start))
			if err != nil || page.URL != origin+tc.path || !strings.Contains(page.Text, tc.text) {
				t.Fatalf("input returned URL %q, text %q, err %v", page.URL, page.Text, err)
			}
			if tc.name == "popup" {
				tabs, err := e.Tabs(ctx)
				if err != nil || len(tabs) != 2 || !slices.ContainsFunc(tabs, func(tab b.Tab) bool {
					return tab.Active && tab.URL == page.URL
				}) {
					t.Fatalf("expected the popup to be active, got %+v, err %v", tabs, err)
				}
			}
		})
	}
}
