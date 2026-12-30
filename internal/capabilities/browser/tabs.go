package browser

import (
	"context"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"slices"
)

// The window lock owns updates, while listing only reads an immutable snapshot.
func (w *window) refreshTabs(ctx context.Context) bool {
	if engine, ok := w.engine.(contract.TabEngine); ok {
		if tabs, err := engine.Tabs(ctx); err == nil {
			previous := w.tabs.Load()
			w.tabs.Store(&tabs)
			if previous == nil || !slices.Equal(*previous, tabs) {
				return true
			}
		}
	}
	return false
}
