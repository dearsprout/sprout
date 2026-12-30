package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

const eventPageSize = 128
const eventRescan = 4 * time.Second
const eventGap = 50 * time.Millisecond

// settleEvents lets a burst of commits share one read. A running turn commits
// often, and every open stream would otherwise query once per commit.
func settleEvents(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(eventGap):
	}
}

func (a *httpCore) watchEvents() <-chan struct{} {
	if a == nil || a.source == nil {
		return nil
	}
	return a.source.EventChanges()
}

func cursor(r *http.Request) (int64, error) {
	input := r.Header.Get("Last-Event-ID")
	if input == "" {
		input = r.URL.Query().Get("afterSeq")
	}
	if input == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(input, 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("invalid event cursor")
	}
	return n, nil
}

func (a *conversationRoutes) events(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if !validID(w, sessionID) {
		return
	}
	read := func(ctx context.Context, after int64) ([]chatdata.Event, error) {
		events, err := a.store.Events(ctx, sessionID, after, eventPageSize)
		if err != nil {
			return nil, err
		}
		return events, a.eventIcons(ctx, events)
	}
	streamEvents(a.httpCore, w, r, "", nil, read, func(e chatdata.Event) int64 { return e.Seq })
}

func streamEvents[T any](a *httpCore, w http.ResponseWriter, r *http.Request, eventName string,
	next func(context.Context) (time.Time, error), read func(context.Context, int64) ([]T, error), sequence func(T) int64) {
	after, err := cursor(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	select {
	case a.streams <- struct{}{}:
		defer func() { <-a.streams }()
	default:
		writeError(w, http.StatusServiceUnavailable, "capacity")
		return
	}

	wake := a.watchEvents()
	records, err := read(r.Context(), after)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}

	rc := http.NewResponseController(w)
	flush := func() error {
		err := rc.Flush()
		_ = rc.SetWriteDeadline(time.Time{})
		return err
	}
	write := func(value string) error {
		if err := rc.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return err
		}
		_, err := fmt.Fprint(w, value)
		return err
	}
	if write(": connected\n\n") != nil || flush() != nil {
		return
	}
	eventLine := ""
	if eventName != "" {
		eventLine = "event: " + eventName + "\n"
	}

	poll := time.NewTimer(eventRescan)
	defer poll.Stop()
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	for r.Context().Err() == nil {
		last := after
		for _, event := range records {
			seq := sequence(event)
			if seq <= after {
				continue
			}
			if named, ok := any(event).(interface{ EventName() string }); ok {
				eventLine = "event: " + named.EventName() + "\n"
			}
			data, err := json.Marshal(wireLists(event))
			if err != nil || write(fmt.Sprintf("%sid: %d\ndata: %s\n\n", eventLine, seq, data)) != nil {
				return
			}
			after = seq
		}
		if after > last && flush() != nil {
			return
		}
		if len(records) < eventPageSize || after == last {
			delay := eventRescan
			if next != nil {
				at, err := next(r.Context())
				if err != nil {
					delay = time.Second
				} else if !at.IsZero() {
					delay = min(delay, max(time.Millisecond, time.Until(at)))
				}
			}
			poll.Reset(delay)
			select {
			case <-r.Context().Done():
				return
			case <-keepalive.C:
				if write(": keepalive\n\n") != nil || flush() != nil {
					return
				}
			case <-poll.C:
			case <-wake:
				settleEvents(r.Context())
			}
		}
		wake = a.watchEvents()
		records, err = read(r.Context(), after)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				a.logger.ErrorContext(r.Context(), "read event stream", telemetry.FailureAt("events.read", err))
				code := "stream_unavailable"
				if errors.Is(err, activitydata.ErrRefresh) {
					code = "activity_refresh_required"
				}
				data, _ := json.Marshal(HTTPError{Code: code, Error: errorText(code)})
				if write("event: error\ndata: "+string(data)+"\n\n") == nil {
					_ = flush()
				}
			}
			return
		}
	}
}
