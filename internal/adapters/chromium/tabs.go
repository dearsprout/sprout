package chromium

import (
	"context"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"sort"
	"time"
)

var _ contract.TabEngine = (*engine)(nil)

func (e *engine) Tabs(ctx context.Context) ([]contract.Tab, error) {
	release, err := e.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return e.tabs(ctx)
}
func (e *engine) tabs(ctx context.Context) ([]contract.Tab, error) {
	var result struct {
		Infos []struct {
			ID    string `json:"targetId"`
			Type  string `json:"type"`
			URL   string `json:"url"`
			Title string `json:"title"`
		} `json:"targetInfos"`
	}
	if err := e.pipe.call(ctx, "Target.getTargets", "", nil, &result); err != nil {
		return nil, err
	}
	e.documents.mu.Lock()
	defer e.documents.mu.Unlock()
	tabs := []contract.Tab{}
	for _, t := range result.Infos {
		if t.Type == "page" && e.documents.pages[t.ID] != nil {
			tabs = append(tabs, contract.Tab{ID: t.ID, URL: t.URL, Title: t.Title, Active: t.ID == e.documents.target})
		}
	}
	sort.Slice(tabs, func(i, j int) bool { return tabs[i].ID < tabs[j].ID })
	return tabs, nil
}
func (e *engine) NewTab(ctx context.Context, address, origin string) (contract.Page, error) {
	release, err := e.enter(ctx)
	if err != nil {
		return contract.Page{}, err
	}
	defer release()
	if origin != "" && permissions.Origin(address) != origin {
		return contract.Page{}, contract.ErrBlocked
	}
	if address == "" && origin == "" {
		address = "about:blank"
	}
	if address != "about:blank" {
		if err = e.network.validateURL(ctx, address); err != nil {
			return contract.Page{}, err
		}
	}
	e.documents.mu.Lock()
	full := len(e.documents.pages) >= 12
	e.documents.mu.Unlock()
	if full {
		return contract.Page{}, contract.ErrCapacity
	}
	var result struct {
		ID string `json:"targetId"`
	}
	if err = e.pipe.call(ctx, "Target.createTarget", "", map[string]any{"url": "about:blank", "background": false}, &result); err != nil {
		return contract.Page{}, err
	}
	if err = e.selectTab(ctx, result.ID); err != nil {
		_ = e.pipe.call(ctx, "Target.closeTarget", "", map[string]string{"targetId": result.ID}, nil)
		return contract.Page{}, err
	}
	e.documents.setOrigin(origin, result.ID)
	e.network.scope.setOrigin(origin)
	if address == "about:blank" {
		return e.inspect(ctx, "", e.documents.blockedCount.Load())
	}
	return e.navigate(ctx, address)
}
func (e *engine) SwitchTab(ctx context.Context, id, origin string) (contract.Page, error) {
	release, err := e.enter(ctx)
	if err != nil {
		return contract.Page{}, err
	}
	defer release()
	tabs, err := e.tabs(ctx)
	if err != nil {
		return contract.Page{}, err
	}
	found := false
	for _, t := range tabs {
		if t.ID == id {
			found = true
			if origin != "" && permissions.Origin(t.URL) != origin {
				return contract.Page{}, contract.ErrBlocked
			}
		}
	}
	if !found {
		return contract.Page{}, contract.ErrStale
	}
	if err = e.selectTab(ctx, id); err != nil {
		return contract.Page{}, err
	}
	frame, err := e.topFrame(ctx)
	if err != nil {
		return contract.Page{}, err
	}
	e.documents.setOrigin(origin, frame.ID)
	e.network.scope.setOrigin(origin)
	if err = e.pageCommand(ctx, "Fetch.enable", documentFetch, nil); err != nil {
		return contract.Page{}, err
	}
	// The popup's first navigation may have been stopped before its site was
	// approved. Reuse the private GET target instead of observing Chrome's error page.
	if origin != "" && e.documents.hasNavigationBlock() {
		return e.navigate(ctx, origin)
	}
	return e.inspect(ctx, "", e.documents.blockedCount.Load())
}
func (e *engine) CloseTab(ctx context.Context, id string) (contract.Page, error) {
	release, err := e.enter(ctx)
	if err != nil {
		return contract.Page{}, err
	}
	defer release()
	tabs, err := e.tabs(ctx)
	if err != nil {
		return contract.Page{}, err
	}
	if len(tabs) <= 1 {
		return contract.Page{}, contract.ErrInvalid
	}
	found, active := false, false
	for _, t := range tabs {
		if t.ID == id {
			found, active = true, t.Active
		}
	}
	if !found {
		return contract.Page{}, contract.ErrStale
	}
	if active {
		var next string
		for _, t := range tabs {
			if t.ID != id && (e.documents.origin == "" || permissions.Origin(t.URL) == e.documents.origin) {
				next = t.ID
				break
			}
		}
		if next == "" {
			return contract.Page{}, contract.ErrBlocked
		}
		if err = e.selectTab(ctx, next); err != nil {
			return contract.Page{}, err
		}
	}
	if err = e.pipe.call(ctx, "Target.closeTarget", "", map[string]string{"targetId": id}, nil); err != nil {
		return contract.Page{}, err
	}
	return e.inspect(ctx, "", e.documents.blockedCount.Load())
}
func (e *engine) selectTab(ctx context.Context, id string) error {
	for {
		e.documents.mu.Lock()
		p := e.documents.pages[id]
		if p != nil && p.ready {
			e.documents.target, e.documents.session, e.documents.frame, e.documents.origin = p.target, p.session, p.frame, p.origin
			e.documents.mu.Unlock()
			break
		}
		e.documents.mu.Unlock()
		if err := pause(ctx, 10*time.Millisecond); err != nil {
			return err
		}
	}
	e.forgetObservation()
	// The manager refreshes the media subscription after committing the new
	// revision. Invalidating here prevents an old frame authorizing new-tab input.
	return e.pipe.call(ctx, "Target.activateTarget", "", map[string]string{"targetId": id}, nil)
}

// Snapshot attached tabs without a CDP round trip between target validation
// and input dispatch. Only attached pages can be selected by activatePopup.
func (g *documentGuard) tabIDs() map[string]bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	ids := make(map[string]bool, len(g.pages))
	for id := range g.pages {
		ids[id] = true
	}
	return ids
}

func (e *engine) activatePopup(ctx context.Context, before map[string]bool) error {
	deadline := time.Now().Add(2 * time.Second)
	for {
		tabs, err := e.tabs(ctx)
		if err != nil {
			return err
		}
		pending := false
		for _, t := range tabs {
			if before[t.ID] {
				continue
			}
			if t.URL == "" || t.URL == "about:blank" {
				pending = true
				continue
			}
			if e.documents.origin == "" || permissions.Origin(t.URL) == e.documents.origin {
				return e.selectTab(ctx, t.ID)
			}
		}
		if !pending || time.Now().After(deadline) {
			return nil
		}
		if err := pause(ctx, 20*time.Millisecond); err != nil {
			return err
		}
	}
}
