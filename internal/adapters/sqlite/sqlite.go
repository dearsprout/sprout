// Package sqlite composes the repositories on one SQLite database.
package sqlite

import (
	"context"

	activitystore "github.com/dearsprout/sprout/internal/adapters/sqlite/activity"
	appsstore "github.com/dearsprout/sprout/internal/adapters/sqlite/apps"
	artifactsstore "github.com/dearsprout/sprout/internal/adapters/sqlite/artifacts"
	browserstore "github.com/dearsprout/sprout/internal/adapters/sqlite/browser"
	chatstore "github.com/dearsprout/sprout/internal/adapters/sqlite/chat"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	connectorstore "github.com/dearsprout/sprout/internal/adapters/sqlite/connector"
	feedstore "github.com/dearsprout/sprout/internal/adapters/sqlite/feed"
	goalsstore "github.com/dearsprout/sprout/internal/adapters/sqlite/goals"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	mailboxstore "github.com/dearsprout/sprout/internal/adapters/sqlite/mailbox"
	notificationstore "github.com/dearsprout/sprout/internal/adapters/sqlite/notification"
	permissionsstore "github.com/dearsprout/sprout/internal/adapters/sqlite/permissions"
	processstore "github.com/dearsprout/sprout/internal/adapters/sqlite/process"
	schedulesstore "github.com/dearsprout/sprout/internal/adapters/sqlite/schedules"
	settingsstore "github.com/dearsprout/sprout/internal/adapters/sqlite/settings"
	stickerstore "github.com/dearsprout/sprout/internal/adapters/sqlite/stickers"
	voicestore "github.com/dearsprout/sprout/internal/adapters/sqlite/voice"
	webstore "github.com/dearsprout/sprout/internal/adapters/sqlite/web"
	widgetstore "github.com/dearsprout/sprout/internal/adapters/sqlite/widgets"
	workstore "github.com/dearsprout/sprout/internal/adapters/sqlite/work"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

// Store implements the storage ports of the configured features.
type Store struct {
	*common.DB
	*activitystore.ActivityStore
	*artifactsstore.ArtifactsStore
	*browserstore.BrowserStore
	*chatstore.ChatStore
	*connectorstore.ConnectorStore
	*feedstore.FeedStore
	*goalsstore.GoalsStore
	*ideasstore.IdeasStore
	proactivitydata.PublicationService
	*mailboxstore.MailboxStore
	*notificationstore.NotificationStore
	*permissionsstore.PermissionsStore
	*processstore.ProcessStore
	*schedulesstore.SchedulesStore
	*settingsstore.SettingsStore
	*appsstore.AppsStore
	*voicestore.VoiceStore
	*webstore.WebStore
	*stickerstore.StickerStore
	*widgetstore.WidgetStore
	*workstore.WorkStore
}

func Open(ctx context.Context, path string, rules *common.Policies) (*Store, error) {
	db, err := common.Open(ctx, path, rules)
	if err != nil {
		return nil, err
	}
	ideas := &ideasstore.IdeasStore{DB: db}
	var publication proactivitydata.PublicationService
	if rules != nil && rules.NewPublication != nil {
		publication = rules.NewPublication(ideas, rules.Ideas)
	}
	return &Store{DB: db,
		ActivityStore:      &activitystore.ActivityStore{DB: db},
		ArtifactsStore:     &artifactsstore.ArtifactsStore{DB: db},
		BrowserStore:       &browserstore.BrowserStore{DB: db},
		ChatStore:          &chatstore.ChatStore{DB: db},
		ConnectorStore:     &connectorstore.ConnectorStore{DB: db},
		FeedStore:          &feedstore.FeedStore{DB: db},
		GoalsStore:         &goalsstore.GoalsStore{DB: db},
		IdeasStore:         ideas,
		PublicationService: publication,
		MailboxStore:       &mailboxstore.MailboxStore{DB: db, Purge: chatstore.PurgeSession},
		NotificationStore:  &notificationstore.NotificationStore{DB: db},
		PermissionsStore:   &permissionsstore.PermissionsStore{DB: db},
		ProcessStore:       &processstore.ProcessStore{DB: db},
		SchedulesStore:     &schedulesstore.SchedulesStore{DB: db},
		SettingsStore:      &settingsstore.SettingsStore{DB: db},
		AppsStore:          &appsstore.AppsStore{DB: db},
		VoiceStore:         &voicestore.VoiceStore{DB: db},
		WebStore:           &webstore.WebStore{DB: db},
		StickerStore:       &stickerstore.StickerStore{DB: db},
		WidgetStore:        &widgetstore.WidgetStore{DB: db},
		WorkStore:          &workstore.WorkStore{DB: db},
	}, nil
}
