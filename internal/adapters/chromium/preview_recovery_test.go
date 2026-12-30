package chromium

import (
	"github.com/dearsprout/sprout/internal/adapters/exec/snapshots"
	sqlitepkg "github.com/dearsprout/sprout/internal/adapters/sqlite"
	policies "github.com/dearsprout/sprout/internal/bootstrap/policies"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"

	"path/filepath"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/capabilities/browser"

	server "github.com/dearsprout/sprout/internal/transport/http"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestChromiumPreviewRetainsWindowAfterDNSFailure(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("requires an explicit isolated Chromium executable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store, err := sqlitepkg.Open(ctx, filepath.Join(t.TempDir(), "browser.sqlite"), policies.New())
	liveCheck(t, err)
	defer store.Close()
	liveCheck(t, store.Migrate(ctx))
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	liveCheck(t, err)

	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, "<title>Retained browser</title><p>Same task document</p>")
	}))
	defer fixture.Close()
	const site = "http://retention.test"
	launcher := &previewTestLauncher{Launcher: New(Config{Executable: executable})}
	launcher.testHosts = map[string]string{"retention.test:80": strings.TrimPrefix(fixture.URL, "http://")}
	life, stop := context.WithCancel(ctx)
	files, err := snapshots.NewFileSnapshots(store, t.TempDir())
	liveCheck(t, err)
	defer files.Close()
	manager := browser.New(life, store, launcher, browser.WithSnapshots(files))
	defer func() { stop(); manager.Wait() }()

	const id = "dns-recovery-window"
	result, err := manager.OpenApproved(ctx, session.ID, "", id, "", site+"/task", site)
	liveCheck(t, err)
	for _, kind := range []string{"takeover", "return"} {
		result, err = manager.Act(ctx, session.ID, id, browsercontract.User, browsercontract.Action{Kind: kind, Revision: result.Run.Revision})
		liveCheck(t, err)
	}
	before := result.Run

	api := httptest.NewServer(server.New(store, server.Config{Browser: manager}))
	defer api.Close()
	route := api.URL + "/api/v1/sessions/" + session.ID + "/browser-runs/" + id
	request := func(suffix string) (int, string, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, route+suffix, nil)
		liveCheck(t, err)
		response, err := api.Client().Do(req)
		liveCheck(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		liveCheck(t, err)
		return response.StatusCode, response.Header.Get("Content-Type"), body
	}
	snapshot := func() browsercontract.Snapshot {
		t.Helper()
		status, _, body := request("")
		if status != http.StatusOK {
			t.Fatalf("window GET returned %d", status)
		}
		var state browsercontract.Snapshot
		liveCheck(t, json.Unmarshal(body, &state))
		return state
	}
	checkPNG := func() {
		t.Helper()
		status, mime, picture := request("/preview")
		if status != http.StatusOK || mime != "image/png" || !strings.HasPrefix(string(picture), "\x89PNG\r\n\x1a\n") {
			t.Fatalf("expected PNG, status %d, type %q", status, mime)
		}
	}
	checkPNG()
	e := launcher.engine
	savedNetwork := e.network
	var failedDNS atomic.Int32
	release, err := e.enter(ctx)
	liveCheck(t, err)
	e.network.testHosts = nil
	e.network.resolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		failedDNS.Add(1)
		return nil, errors.New("isolated DNS outage")
	}}
	release()

	status, _, payload := request("/preview")
	after := snapshot()
	if after.Status != browsercontract.Ready || after.ID != before.ID || after.Revision != before.Revision ||
		after.Controller != browsercontract.Assistant || after.URL != before.URL {
		t.Fatalf("a read-only preview changed the window: %s/%d → %s/%d, HTTP %d, %s",
			before.Status, before.Revision, after.Status, after.Revision, status, payload)
	}
	if failedDNS.Load() == 0 || status != http.StatusServiceUnavailable || !strings.Contains(string(payload), `"code":"network_unavailable"`) {
		t.Fatalf("DNS failure returned HTTP %d, %s (%d resolver requests)", status, payload, failedDNS.Load())
	}

	release, err = e.enter(ctx)
	liveCheck(t, err)
	e.network = savedNetwork
	release()
	checkPNG()
	restored := snapshot()
	if restored.Revision != before.Revision || restored.Status != browsercontract.Ready {
		t.Fatalf("preview recovery changed the window: %s/%d", restored.Status, restored.Revision)
	}

	// Stop only the process this test launched. No preview or action should
	// be necessary for the manager to notice the interruption.
	liveCheck(t, e.cmd.Process.Kill())
	finished := make(chan struct{})
	go func() {
		manager.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("manager did not observe process exit")
	}
	if closed := snapshot(); closed.Status != browsercontract.Interrupted || closed.Reason != "browser_exited" || !closed.PreviewAvailable {
		t.Fatalf("dead Chromium: %s/%s preview=%t", closed.Status, closed.Reason, closed.PreviewAvailable)
	}
	checkPNG()
}

type previewTestLauncher struct {
	*Launcher
	engine *engine
}

func TestCaptureRejectionChecksWhetherDocumentSurvived(t *testing.T) {
	for _, tc := range []struct {
		name   string
		alive  bool
		expect error
	}{
		{"document available", true, browsercontract.ErrPreviewUnavailable},
		{"target gone", false, browsercontract.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &engine{}
			e.documents = newDocumentGuard(&e.pipe)
			e.documents.setSession("page-session")
			commands, replies := startTestProtocol(t, &e.pipe, nil)
			result := make(chan error, 1)
			go func() {
				_, _, err := e.capturePNG(t.Context())
				result <- err
			}()
			capture := receiveCDPCommand(t, commands)
			if capture.Method != "Page.captureScreenshot" {
				t.Fatalf("expected screenshot, got %q", capture.Method)
			}
			sendCDPFrame(t, replies, map[string]any{"id": capture.ID, "error": map[string]int{"code": -32000}})
			probe := receiveCDPCommand(t, commands)
			if probe.Method != "Page.getFrameTree" || probe.Session != capture.Session {
				t.Fatalf("window check used %q, session %q", probe.Method, probe.Session)
			}
			if tc.alive {
				sendCDPFrame(t, replies, map[string]any{"id": probe.ID, "result": map[string]any{
					"frameTree": map[string]any{"frame": map[string]string{"id": "page", "url": "about:blank"}},
				}})
			} else {
				sendCDPFrame(t, replies, map[string]any{"id": probe.ID, "error": map[string]int{"code": -32001}})
			}
			if err := <-result; !errors.Is(err, tc.expect) {
				t.Fatalf("capture error = %v, want %v", err, tc.expect)
			}
		})
	}
}

func (l *previewTestLauncher) Launch(ctx context.Context) (browsercontract.Engine, error) {
	instance, err := l.Launcher.Launch(ctx)
	if err == nil {
		l.engine = instance.(*engine)
	}
	return instance, err
}
