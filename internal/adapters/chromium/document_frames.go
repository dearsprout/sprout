package chromium

import (
	"cmp"
	"encoding/json"
	"fmt"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

func (g *documentGuard) handleFrame(f frame) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if f.ID != 0 {
		return g.handleChildReply(f)
	}
	switch f.Method {
	case "Page.frameRequestedNavigation", "Page.frameStartedNavigating", "Page.navigatedWithinDocument", "Page.frameStoppedLoading":
		var event struct {
			FrameID     string `json:"frameId"`
			Disposition string `json:"disposition"`
		}
		if err := json.Unmarshal(f.Params, &event); err != nil {
			return err
		}
		for _, p := range g.pages {
			if p.session != f.Session || cmp.Or(p.frame, p.target) != event.FrameID {
				continue
			}
			switch f.Method {
			case "Page.frameRequestedNavigation", "Page.frameStartedNavigating":
				// Form submission can be requested before the browser starts
				// loading. A popup or download won't commit in this frame.
				if (event.Disposition == "" || event.Disposition == "currentTab") && p.navigating == nil {
					p.navigating = make(chan struct{})
				}
			case "Page.navigatedWithinDocument":
				p.revision++
				p.finishNavigation()
			case "Page.frameStoppedLoading":
				p.finishNavigation() // cancelled or no-content response
			}
		}
		return nil
	case "Page.frameNavigated":
		var event struct {
			Frame struct {
				ID     string `json:"id"`
				Parent string `json:"parentId"`
			} `json:"frame"`
		}
		if err := json.Unmarshal(f.Params, &event); err != nil {
			return err
		}
		if event.Frame.Parent == "" {
			for _, p := range g.pages {
				if p.session == f.Session {
					p.frame = event.Frame.ID
					p.revision++
					p.finishNavigation()
					if f.Session == g.session {
						g.frame = event.Frame.ID
					}
				}
			}
		}
		return nil
	case "Fetch.requestPaused":
		return g.continueDocument(f)
	case "Page.javascriptDialogOpening":
		if f.Session == g.session {
			return g.send("Page.handleJavaScriptDialog", g.session, map[string]any{"accept": false})
		}
	case "Target.attachedToTarget":
		return g.attachChild(f)
	case "Target.detachedFromTarget":
		var event struct {
			Session string `json:"sessionId"`
		}
		if err := json.Unmarshal(f.Params, &event); err != nil {
			return fmt.Errorf("%w: decode Chromium target removal", browsercontract.ErrUnavailable)
		}
		delete(g.children, event.Session)
		for id, p := range g.pages {
			if p.session == event.Session {
				p.finishNavigation()
				delete(g.pages, id)
			}
		}
	}
	return nil
}

func (g *documentGuard) attachChild(f frame) error {
	var event struct {
		Session string `json:"sessionId"`
		Waiting bool   `json:"waitingForDebugger"`
		Info    struct {
			ID     string `json:"targetId"`
			Type   string `json:"type"`
			Opener string `json:"openerId"`
		} `json:"targetInfo"`
	}
	if err := json.Unmarshal(f.Params, &event); err != nil || event.Session == "" {
		return fmt.Errorf("%w: decode Chromium target", browsercontract.ErrUnavailable)
	}
	if event.Info.Type == "page" {
		if _, ok := g.pages[event.Info.ID]; ok {
			return nil
		}
		if len(g.pages) >= 12 {
			return g.send("Target.closeTarget", "", map[string]string{"targetId": event.Info.ID})
		}
		origin := g.origin
		if opener := g.pages[event.Info.Opener]; opener != nil {
			origin = opener.origin
		}
		g.pages[event.Info.ID] = &pageDocument{target: event.Info.ID, session: event.Session, origin: origin, frame: event.Info.ID}
		child := &childDocument{waiting: event.Waiting}
		g.children[event.Session] = child
		setup := []struct {
			method string
			params any
		}{
			{"Page.enable", nil}, {"Page.setInterceptFileChooserDialog", map[string]bool{"enabled": true}},
			{"Emulation.setDeviceMetricsOverride", viewportMetrics(g.viewport)},
			{"Fetch.enable", g.fetchSettings()},
		}
		if g.userAgent != nil {
			setup = append(setup, struct {
				method string
				params any
			}{"Emulation.setUserAgentOverride", g.userAgent})
		}
		for _, c := range setup {
			id, err := g.pipe.send(c.method, event.Session, c.params)
			if err != nil {
				return err
			}
			g.pending[id] = event.Session
			if c.method == "Fetch.enable" {
				child.resumeAfter = id
			}
			child.remaining++
		}
		return nil
	}
	if event.Info.Type == "iframe" && g.phonePreview && g.origin == "" {
		if err := g.send("Emulation.setTouchEmulationEnabled", event.Session, phoneTouch()); err != nil {
			return err
		}
		if event.Waiting {
			return g.send("Runtime.runIfWaitingForDebugger", event.Session, nil)
		}
		return nil
	}
	if event.Info.Type != "iframe" || g.origin == "" {
		return nil
	}
	child := &childDocument{waiting: event.Waiting}
	g.children[event.Session] = child
	for _, setup := range []struct {
		method string
		params any
	}{
		{"Target.setAutoAttach", attachIframes(true)},
		{"Network.setBypassServiceWorker", map[string]bool{"bypass": true}},
		{"Network.setCacheDisabled", map[string]bool{"cacheDisabled": true}},
		{"Fetch.enable", g.fetchSettings()},
	} {
		id, err := g.pipe.send(setup.method, event.Session, setup.params)
		if err != nil {
			return fmt.Errorf("%w: configure Chromium frame", browsercontract.ErrUnavailable)
		}
		g.pending[id] = event.Session
		if setup.method == "Fetch.enable" {
			child.resumeAfter = id
		}
		child.remaining++
	}
	return nil
}

func (g *documentGuard) handleChildReply(f frame) error {
	session, ok := g.pending[f.ID]
	if !ok {
		return nil
	}
	delete(g.pending, f.ID)
	child := g.children[session]
	if child == nil {
		return nil // the frame detached before its settings finished
	}
	if f.Error != nil {
		// Do not resume an unconfigured frame. The proxy remains scoped.
		return fmt.Errorf("%w: Chromium frame configuration (%d)", browsercontract.ErrUnavailable, f.Error.Code)
	}
	// Page/Emulation commands need a renderer. Fetch.enable is handled in
	// the browser process, so arm the navigation guard first, then resume the
	// paused renderer rather than waiting for commands it cannot yet answer.
	if f.ID == child.resumeAfter && child.waiting {
		if err := g.send("Runtime.runIfWaitingForDebugger", session, nil); err != nil {
			return err
		}
		child.waiting = false
	}
	child.remaining--
	if child.remaining == 0 {
		for _, p := range g.pages {
			if p.session == session {
				p.ready = true
			}
		}
		if child.waiting {
			return g.send("Runtime.runIfWaitingForDebugger", session, nil)
		}
	}
	return nil
}
