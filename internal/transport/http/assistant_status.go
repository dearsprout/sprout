package http

import (
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"context"
	"encoding/json"
	"errors"
	"fmt"

	"net/http"
	"time"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

const (
	assistantStatusPoll    = time.Second
	assistantStatusRefresh = 10 * time.Second
)

func (a *activityRoutes) readAssistantStatus(ctx context.Context, sessionID string) (activitydata.AssistantStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return a.store.AssistantStatus(ctx, sessionID)
}

func (a *activityRoutes) assistantStatus(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if !validID(w, sessionID) {
		return
	}
	status, err := a.readAssistantStatus(r.Context(), sessionID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (a *activityRoutes) assistantStatusEvents(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if !validID(w, sessionID) {
		return
	}
	select {
	case a.streams <- struct{}{}:
		defer func() { <-a.streams }()
	default:
		writeError(w, http.StatusServiceUnavailable, "capacity")
		return
	}
	// A new connection always gets the current snapshot. The old revision may
	// describe an expired lease, so it cannot be used as a replay cursor.
	updates, release := a.subscribeAssistantStatus(sessionID)
	defer release()
	last, err := receiveAssistantStatus(r.Context(), updates)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	rc := http.NewResponseController(w)
	if writeAssistantStatusEvent(w, rc, last) != nil {
		return
	}

	for {
		current, err := receiveAssistantStatus(r.Context(), updates)
		if err != nil {
			if r.Context().Err() == nil && !errors.Is(err, recorderr.ErrNotFound) {
				a.logger.ErrorContext(r.Context(), "read assistant status stream", telemetry.FailureAt("assistant_status.read", err))
			}
			return
		}
		refreshDue := !current.ObservedAt.Before(last.ObservedAt.Add(assistantStatusRefresh))
		leaseExtended := current.ValidUntil.After(last.ValidUntil) &&
			!current.ObservedAt.Before(last.ValidUntil.Add(-2*assistantStatusPoll))
		if current.Revision == last.Revision && !refreshDue && !leaseExtended {
			continue
		}
		if writeAssistantStatusEvent(w, rc, current) != nil {
			return
		}
		last = current
	}
}

func writeAssistantStatusEvent(w http.ResponseWriter, rc *http.ResponseController, status activitydata.AssistantStatus) error {
	data, err := json.Marshal(status)
	if err != nil {
		return err
	}
	if err := rc.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	if _, err := fmt.Fprintf(w, "event: assistant.status\nid: %s\ndata: %s\n\n", status.Revision, data); err != nil {
		return err
	}
	return rc.Flush()
}
