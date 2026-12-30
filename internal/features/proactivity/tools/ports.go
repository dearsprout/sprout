package tools

import (
	"context"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/watchers"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

type Tools struct {
	Scripts *watchers.Service
	*assistantdata.Registration
	Preferences PreferenceStore
	Watchers    data.WatcherStore
}

// PreferenceStore defines storage needed by the preferences tool handlers.
// Proactive follow-up runs for the main chat, so a preference stated in any
// chat applies there.
type PreferenceStore interface {
	PrimarySession(context.Context) (chatdata.Session, error)
	Settings(context.Context, string) (workdata.Settings, error)
	SetSettings(context.Context, string, workdata.Settings) error
}
