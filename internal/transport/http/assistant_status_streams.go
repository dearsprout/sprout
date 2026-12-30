package http

import (
	"context"
	"sync"
	"time"

	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
)

type assistantStatusFeeds struct {
	mu       sync.Mutex
	sessions map[string]*assistantStatusFeed
}

type assistantStatusFeed struct {
	subscribers map[*statusSubscriber]struct{}
	wake        chan struct{}
	cancel      context.CancelFunc
}

type statusSubscriber struct {
	updates chan assistantStatusUpdate
	// Only the session reader advances this deadline. Unrelated commits
	// and a second subscriber must not postpone a stream's refresh.
	refresh time.Time
}

type assistantStatusUpdate struct {
	snapshot activitydata.AssistantStatus
	err      error
	expires  time.Time
}

func (a *activityRoutes) subscribeAssistantStatus(sessionID string) (<-chan assistantStatusUpdate, func()) {
	a.statusFeeds.mu.Lock()
	defer a.statusFeeds.mu.Unlock()
	if a.statusFeeds.sessions == nil {
		a.statusFeeds.sessions = make(map[string]*assistantStatusFeed)
	}
	feed := a.statusFeeds.sessions[sessionID]
	if feed == nil {
		// The feed is shared by HTTP requests and ends when its last subscriber leaves.
		ctx, cancel := context.WithCancel(context.Background())
		feed = &assistantStatusFeed{
			subscribers: make(map[*statusSubscriber]struct{}),
			wake:        make(chan struct{}, 1), cancel: cancel,
		}
		a.statusFeeds.sessions[sessionID] = feed
		go a.pollAssistantStatus(ctx, sessionID, feed)
	}
	sub := &statusSubscriber{updates: make(chan assistantStatusUpdate, 1)}
	feed.subscribers[sub] = struct{}{}
	select {
	case feed.wake <- struct{}{}:
	default:
	}
	return sub.updates, func() {
		a.statusFeeds.mu.Lock()
		defer a.statusFeeds.mu.Unlock()
		delete(feed.subscribers, sub)
		if len(feed.subscribers) == 0 && a.statusFeeds.sessions[sessionID] == feed {
			delete(a.statusFeeds.sessions, sessionID)
			feed.cancel()
		}
	}
}

func (a *activityRoutes) pollAssistantStatus(ctx context.Context, sessionID string, feed *assistantStatusFeed) {
	timer := time.NewTimer(assistantStatusPoll)
	defer timer.Stop()
	var wake <-chan struct{}
	var revision string
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-wake:
			settleEvents(ctx)
		case <-feed.wake:
		}

		a.statusFeeds.mu.Lock()
		// Collect the recipients before reading. A subscriber that joins during
		// the query requests another observation for its initial snapshot.
		select {
		case <-feed.wake:
		default:
		}
		subscribers := make([]*statusSubscriber, 0, len(feed.subscribers))
		for sub := range feed.subscribers {
			subscribers = append(subscribers, sub)
		}
		a.statusFeeds.mu.Unlock()
		if len(subscribers) == 0 {
			return
		}

		wake = a.watchEvents()
		started := time.Now()
		snapshot, err := a.readAssistantStatus(ctx, sessionID)
		read := assistantStatusUpdate{snapshot: snapshot, err: err,
			expires: started.Add(snapshot.ValidUntil.Sub(snapshot.ObservedAt))}
		delay := assistantStatusPoll
		if wake != nil && err == nil && snapshot.RunningCount == 0 && snapshot.AwaitingApprovalCount == 0 && snapshot.QueuedCount == 0 {
			delay = assistantStatusRefresh
			for _, sub := range subscribers {
				if snapshot.Revision != revision || !sub.refresh.After(snapshot.ObservedAt) {
					sub.refresh = snapshot.ObservedAt.Add(assistantStatusRefresh)
				}
				delay = min(delay, sub.refresh.Sub(snapshot.ObservedAt))
			}
		}
		revision = snapshot.Revision
		timer.Reset(max(0, time.Until(started.Add(delay))))
		for _, sub := range subscribers {
			updates := sub.updates
			// A stream only needs its latest snapshot. Replace any queued snapshot
			// to keep a slow writer from delaying other streams in this session.
			select {
			case <-updates:
			default:
			}
			updates <- read
		}
	}
}

func receiveAssistantStatus(ctx context.Context, updates <-chan assistantStatusUpdate) (activitydata.AssistantStatus, error) {
	for {
		select {
		case <-ctx.Done():
			return activitydata.AssistantStatus{}, ctx.Err()
		case update := <-updates:
			// Use elapsed local time so a slow query or writer cannot cause a stale
			// snapshot to be sent, even if the database clock is offset.
			if update.err != nil || time.Now().Before(update.expires) {
				return update.snapshot, update.err
			}
		}
	}
}
