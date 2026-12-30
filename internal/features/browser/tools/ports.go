package tools

import (
	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/dearsprout/sprout/internal/features/browser/grounding"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

type Tools struct {
	*assistantdata.Registration
	BrowserGrounding grounding.Model
	ModelImageInput  func(string) bool
	Conversation     delegationdata.ConversationStore
	WorkspaceFiles   workspacefs.Service
}

// Without vision, keep the DOM path and return a recoverable tool receipt
// for visual-only targets. Never send a frame to a text-only observer.
func (r *Tools) ground(w workdata.Work) browser.Grounder {
	if r.BrowserGrounding == nil || !w.BrowserVision() && !w.AcceptsImages(r.ModelImageInput) {
		return nil
	}
	return grounding.Bind(r.BrowserGrounding, w.Model)
}
