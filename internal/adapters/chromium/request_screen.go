package chromium

import (
	"context"
	"encoding/json"
	"errors"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"log/slog"
	"strings"
	"time"
)

// RequestScreen evaluates actual paused request carriers after network/site
// checks. It cannot grant navigation, execute CDP commands or widen an origin.
type RequestScreen func(context.Context, string, map[string]string) error

type screenJob struct {
	frame   frame
	id, url string
	headers map[string]string
}

func (g *documentGuard) startScreen(parent context.Context, screen RequestScreen) {
	if screen == nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	g.screenCancel = cancel
	g.screenQueue = make(chan screenJob, 64)
	for range 2 {
		g.screenWG.Add(1)
		go func() {
			defer g.screenWG.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case job := <-g.screenQueue:
					if ctx.Err() != nil {
						return
					}
					reviewCtx, cancel := context.WithTimeout(ctx, 7*time.Minute)
					err := screen(reviewCtx, job.url, job.headers)
					cancel()
					if ctx.Err() != nil {
						return
					}
					g.mu.Lock()
					var sendErr error
					if err != nil {
						// Do not log URL query, headers, response body or model rationale.
						slog.InfoContext(ctx, "browser request screen blocked", "target_session", job.frame.Session, "reason", "security_screen")
						sendErr = g.send("Fetch.failRequest", job.frame.Session, map[string]string{"requestId": job.id, "errorReason": "BlockedByClient"})
						for _, p := range g.pages {
							if p.session == job.frame.Session && isDocumentRequest(job.frame, p.frame) {
								p.blockedErr = contract.ErrBlocked
								p.blockedOrigin = p.origin
								g.blockedCount.Add(1)
								p.finishNavigation()
							}
						}
					} else {
						sendErr = g.continueDocumentChecked(job.frame, true)
					}
					g.mu.Unlock()
					if sendErr != nil {
						slog.Debug("browser request screen delivery failed")
					}
				}
			}
		}()
	}
}
func (g *documentGuard) stopScreen() {
	if g.screenCancel != nil {
		g.screenCancel()
		g.screenWG.Wait()
	}
}
func (g *documentGuard) fetchSettings() map[string]any {
	if g.screenQueue == nil {
		return documentFetch
	}
	// Cover request metadata for subresources as well as top-level navigation;
	// HTTPS CONNECT in the network proxy cannot inspect encrypted carriers.
	return map[string]any{"patterns": []map[string]string{{"urlPattern": "*", "requestStage": "Request"}}}
}
func (g *documentGuard) screenRequest(f frame, id, url string, raw json.RawMessage) error {
	if url == "about:blank" || strings.HasPrefix(url, "data:") || strings.HasPrefix(url, "blob:") {
		return g.send("Fetch.continueRequest", f.Session, map[string]string{"requestId": id})
	}
	var headers map[string]string
	if len(raw) > 0 && json.Unmarshal(raw, &headers) != nil {
		return errors.New("invalid browser request headers")
	}
	select {
	case g.screenQueue <- screenJob{f, id, url, headers}:
		return nil
	default:
		// Bounded fail-closed backpressure. Never drop a request by continuing it.
		return g.send("Fetch.failRequest", f.Session, map[string]string{"requestId": id, "errorReason": "BlockedByClient"})
	}
}

// A denied image/script is not a denied document. Preserve observation of the
// page and its host control metadata when an individual resource fails review.
func isDocumentRequest(f frame, mainFrame string) bool {
	var v struct {
		ResourceType string `json:"resourceType"`
		FrameID      string `json:"frameId"`
	}
	return json.Unmarshal(f.Params, &v) == nil && v.ResourceType == "Document" && (mainFrame == "" || v.FrameID == mainFrame)
}
