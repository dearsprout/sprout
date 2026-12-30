package background

import (
	"context"
	"log/slog"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/notification"
	sqlitepkg "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/features/notifications"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func NotificationProvider(cfg notification.APNSConfig, log *slog.Logger) notifications.Provider {
	if !cfg.Requested() {
		return nil
	}
	provider, err := notification.NewAPNS(cfg)
	if err != nil {
		log.Warn("iOS push is unavailable", telemetry.FailureAt("push.ios", err))
		return nil
	}
	return provider
}

func RunNotifications(ctx context.Context, store *sqlitepkg.Store, dispatcher notifications.Dispatcher, log *slog.Logger) {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for ctx.Err() == nil {
		wake := store.Changes.Push.Watch()
		delay := time.Second
		for count := 0; count < 16 && ctx.Err() == nil; count++ {
			attempt, cancel := context.WithTimeout(ctx, 12*time.Second)
			found, err := dispatcher.DispatchOne(attempt, time.Now())
			cancel()
			if err != nil {
				if ctx.Err() == nil {
					log.Warn("notification queue failed", telemetry.FailureAt("notifications.dispatch", err))
					wake = nil
				}
				break
			}
			if !found {
				next, err := store.NextNotification(ctx)
				if err == nil {
					delay = 15 * time.Second
					if !next.IsZero() {
						delay = min(delay, time.Until(next))
						if delay <= 0 {
							delay = time.Second
						}
					}
				} else if ctx.Err() == nil {
					log.Warn("notification queue failed", telemetry.FailureAt("notifications.next", err))
				}
				break
			}
		}
		timer.Reset(delay)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-wake:
		}
	}
}
