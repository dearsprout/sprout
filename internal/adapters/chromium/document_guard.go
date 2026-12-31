package chromium

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

// The action slot serializes policy changes. The guard mutex shares the policy
// with the CDP reader, which owns child attachment order. The proxy applies the
// origin limit before an out-of-process iframe can attach to CDP.
type documentGuard struct {
	phonePreview bool
	screenCancel context.CancelFunc
	screenQueue  chan screenJob
	screenWG     sync.WaitGroup
	pipe         *protocol
	mu           sync.Mutex
	target       string
	session      string
	frame        string
	origin       string
	blockedCount atomic.Uint64
	children     map[string]*childDocument
	pending      map[int]string
	pages        map[string]*pageDocument
	userAgent    map[string]any
	viewport     browsercontract.Viewport
	policy       browsercontract.NavigationPolicy
}

type pageDocument struct {
	target, session, frame, origin string
	navigating                     chan struct{}
	revision                       uint64
	blockedOrigin                  string
	blockedURL                     string
	blockedErr                     error
	ready                          bool
}

func (p *pageDocument) finishNavigation() {
	if p.navigating != nil {
		close(p.navigating)
		p.navigating = nil
	}
}

func (g *documentGuard) navigationState() (<-chan struct{}, uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p := g.pages[g.target]; p != nil {
		return p.navigating, p.revision
	}
	return nil, 0
}

type childDocument struct {
	remaining   int
	waiting     bool
	resumeAfter int
}

func newDocumentGuard(pipe *protocol) *documentGuard {
	return &documentGuard{
		pipe:     pipe,
		viewport: browsercontract.Viewport{Width: browsercontract.DefaultViewportWidth, Height: browsercontract.DefaultViewportHeight},
		children: make(map[string]*childDocument), pending: make(map[int]string), pages: make(map[string]*pageDocument),
	}
}

func (g *documentGuard) setTarget(target string) {
	g.mu.Lock()
	g.target = target
	g.mu.Unlock()
}

func (g *documentGuard) setSession(session string) {
	g.mu.Lock()
	g.session = session
	g.pages[g.target] = &pageDocument{target: g.target, session: session, ready: true}
	g.mu.Unlock()
}

func (g *documentGuard) isRootSession(session string) bool {
	return session != "" && session == g.rootSession()
}

func (g *documentGuard) rootSession() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.session
}

func (g *documentGuard) setOrigin(origin, frame string) {
	g.mu.Lock()
	g.origin, g.frame = origin, frame
	if p := g.pages[g.target]; p != nil {
		p.origin, p.frame = origin, frame
		if permissions.Origin(p.blockedURL) != origin {
			p.blockedOrigin, p.blockedURL, p.blockedErr = "", "", nil
		}
	}
	g.mu.Unlock()
}

var documentFetch = map[string]any{"patterns": []map[string]string{{
	"urlPattern": "*", "resourceType": "Document", "requestStage": "Request",
}}}

func attachIframes(enabled bool) map[string]any {
	params := map[string]any{
		"autoAttach": enabled, "waitForDebuggerOnStart": enabled, "flatten": true,
	}
	if enabled {
		params["filter"] = []map[string]any{{"type": "iframe"}, {"exclude": true}}
	}
	return params
}

func (g *documentGuard) enable(ctx context.Context, origin, frame string) error {
	g.setOrigin(origin, frame)
	if err := g.pipe.call(ctx, "Network.setBypassServiceWorker", g.session, map[string]bool{"bypass": true}, nil); err != nil {
		return err
	}
	if err := g.pipe.call(ctx, "Network.setCacheDisabled", g.session, map[string]bool{"cacheDisabled": true}, nil); err != nil {
		return err
	}
	if err := g.pipe.call(ctx, "Fetch.enable", g.session, g.fetchSettings(), nil); err != nil {
		return err
	}
	return g.pipe.call(ctx, "Target.setAutoAttach", g.session, attachIframes(true), nil)
}

func (g *documentGuard) disable(ctx context.Context) error {
	if err := g.pipe.call(ctx, "Target.setAutoAttach", g.session, attachIframes(false), nil); err != nil {
		return err
	}
	if err := g.pipe.call(ctx, "Fetch.disable", g.session, nil, nil); err != nil {
		return err
	}
	if err := g.pipe.call(ctx, "Network.setBypassServiceWorker", g.session, map[string]bool{"bypass": false}, nil); err != nil {
		return err
	}
	if err := g.pipe.call(ctx, "Network.setCacheDisabled", g.session, map[string]bool{"cacheDisabled": false}, nil); err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.origin, g.frame = "", ""
	if p := g.pages[g.target]; p != nil {
		p.origin, p.frame = "", ""
	}
	return nil
}

func (g *documentGuard) continueDocument(f frame) error { return g.continueDocumentChecked(f, false) }
func (g *documentGuard) continueDocumentChecked(f frame, screened bool) error {
	var event struct {
		ResourceType string `json:"resourceType"`
		RequestID    string `json:"requestId"`
		FrameID      string `json:"frameId"`
		Request      struct {
			URL     string          `json:"url"`
			Method  string          `json:"method"`
			Headers json.RawMessage `json:"headers"`
		} `json:"request"`
	}
	if err := json.Unmarshal(f.Params, &event); err != nil || event.RequestID == "" {
		return fmt.Errorf("%w: decode Chromium document request", browsercontract.ErrUnavailable)
	}
	params := map[string]string{"requestId": event.RequestID}
	// Only top-level documents need a site grant. Embedded documents and all
	// other public page resources use the same outbound network protections.
	var root *pageDocument
	for _, p := range g.pages {
		if p.session == f.Session {
			root = p
			break
		}
	}
	// A completed model review cannot revive a revoked window/site grant.
	if screened && root != nil && root.origin != "" && g.policy != nil {
		allowed, err := g.allowNavigationLocked(root.origin)
		if err != nil || !allowed {
			return g.send("Fetch.failRequest", f.Session, map[string]string{"requestId": event.RequestID, "errorReason": "BlockedByClient"})
		}
	}
	if (event.ResourceType == "Document" || event.ResourceType == "") && root != nil && event.FrameID == root.frame && root.origin != "" && event.Request.URL != "about:blank" && permissions.Origin(event.Request.URL) != root.origin {
		origin := permissions.Origin(event.Request.URL)
		allowed, decisionErr := g.allowNavigationLocked(origin)
		if allowed && decisionErr == nil && (event.Request.Method == "GET" || event.Request.Method == "HEAD") {
			if !screened && g.screenQueue != nil {
				return g.screenRequest(f, event.RequestID, event.Request.URL, event.Request.Headers)
			}
			return g.send("Fetch.continueRequest", f.Session, params)
		}
		slog.Warn("Chromium top-level navigation blocked", "target_id", root.target, "session_id", f.Session, "frame_id", event.FrameID, "expected_origin", root.origin, "destination_origin", origin, "method", event.Request.Method, "explicit_denial", decisionErr != nil)
		root.blockedOrigin, root.blockedURL, root.blockedErr = origin, "", decisionErr
		if event.Request.Method == "GET" && decisionErr == nil {
			root.blockedURL = event.Request.URL
		} else {
			root.blockedErr = browsercontract.ErrBlocked
		}
		if f.Session == g.session {
			g.blockedCount.Add(1)
		}
		root.finishNavigation()
		params["errorReason"] = "BlockedByClient"
		return g.send("Fetch.failRequest", f.Session, params)
	}
	if !screened && g.screenQueue != nil {
		return g.screenRequest(f, event.RequestID, event.Request.URL, event.Request.Headers)
	}
	return g.send("Fetch.continueRequest", f.Session, params)
}

func (g *documentGuard) hasNavigationBlock() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	p := g.pages[g.target]
	return p != nil && p.blockedOrigin != ""
}

func (g *documentGuard) navigationError() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p := g.pages[g.target]; p != nil && p.blockedOrigin != "" {
		if p.blockedErr != nil {
			return p.blockedErr
		}
		return &browsercontract.NavigationApproval{Origin: p.blockedOrigin}
	}
	return browsercontract.ErrBlocked
}

func (g *documentGuard) navigationTarget(raw string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p := g.pages[g.target]; p != nil {
		if p.blockedURL != "" && (raw == p.blockedOrigin || raw == p.blockedURL) {
			raw = p.blockedURL
		}
		p.blockedOrigin, p.blockedURL, p.blockedErr = "", "", nil
	}
	return raw
}

func (g *documentGuard) allowNavigationLocked(origin string) (bool, error) {
	if origin == "" {
		return false, browsercontract.ErrBlocked
	}
	if g.policy == nil {
		return false, nil
	}
	// The callback must perform bounded store reads only, never a CDP call.
	return g.policy(context.Background(), origin)
}

func (e *engine) SetNavigationPolicy(policy browsercontract.NavigationPolicy) {
	e.documents.mu.Lock()
	defer e.documents.mu.Unlock()
	e.documents.policy = policy
}

func (g *documentGuard) allowedNavigation(origin string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.allowNavigationLocked(origin)
}

func (g *documentGuard) send(method, session string, params any) error {
	if _, err := g.pipe.send(method, session, params); err != nil {
		return fmt.Errorf("%w: Chromium event command %s", browsercontract.ErrUnavailable, method)
	}
	return nil
}

// Retrying the originating site cannot resolve its blocked redirect. Preserve
// the recorded GET, and return the actionable consent error without CDP input.
func (g *documentGuard) navigationRetryError(raw string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	p := g.pages[g.target]
	if p == nil || p.blockedOrigin == "" || p.blockedOrigin == p.origin || permissions.Origin(raw) != p.origin {
		return nil
	}
	if p.blockedErr != nil {
		return p.blockedErr
	}
	return &browsercontract.NavigationApproval{Origin: p.blockedOrigin}
}
