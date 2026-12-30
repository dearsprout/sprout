package http

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type activityStore interface {
	Activities(context.Context, activitydata.Query) (activitydata.List, error)
	Activity(context.Context, string) (activitydata.Record, error)
	ActivityActions(context.Context, string, activitydata.Query) (activitydata.Page, error)
	ActivityReport(context.Context, string, string, int, *int64) (activitydata.Report, error)
	ActivityEvents(context.Context, int64) ([]activitydata.Update, error)
	StopActivity(context.Context, string) error
}

func activityBase(r *http.Request) (*int64, error) {
	if v := r.URL.Query().Get("baseSeq"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return nil, recorderr.ErrInvalid
		}
		return &n, nil
	}
	return nil, nil
}

func (a *activityRoutes) failActivity(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, activitydata.ErrRefresh) {
		writeError(w, 409, "activity_refresh_required")
		return
	}
	a.fail(w, r, err)
}

func (a *activityRoutes) registerActivity(mux *http.ServeMux) {
	store, ok := a.store.(activityStore)
	if !ok {
		return
	}
	list := func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		limit, ok := pageLimit(query, 30, 100)
		if !ok {
			a.failActivity(w, r, recorderr.ErrInvalid)
			return
		}
		q := activitydata.Query{Limit: limit, Cursor: query.Get("cursor"), Capabilities: query.Get("capabilities")}
		out, err := store.Activities(r.Context(), q)
		if err != nil {
			a.failActivity(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		rows := make([]ActivityRecord, len(out.Activities))
		for i, v := range out.Activities {
			rows[i] = activityRecord(v)
		}
		writeJSON(w, 200, ActivityList{out.Seq, rows, out.NextCursor})
	}
	mux.HandleFunc("GET /api/v1/activity", list)
	mux.HandleFunc("GET /api/v1/activity/{activityId}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("activityId")
		if !validID(w, id) {
			return
		}
		out, err := store.Activity(r.Context(), id)
		if err != nil {
			a.failActivity(w, r, err)
			return
		}
		writeJSON(w, 200, activityRecord(out))
	})
	mux.HandleFunc("GET /api/v1/activity/{activityId}/actions", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("activityId")
		if !validID(w, id) {
			return
		}
		query := r.URL.Query()
		limit, ok := pageLimit(query, 50, 100)
		base, err := activityBase(r)
		if !ok || err != nil {
			a.failActivity(w, r, recorderr.ErrInvalid)
			return
		}
		q := activitydata.Query{Limit: limit, Cursor: query.Get("cursor"), Base: base}
		out, err := store.ActivityActions(r.Context(), id, q)
		if err != nil {
			a.failActivity(w, r, err)
			return
		}
		writeJSON(w, 200, ActivityPage{activityActions(out.Actions), out.Count, out.NextCursor, out.Seq})
	})
	mux.HandleFunc("GET /api/v1/activity/{activityId}/actions/{actionId}", func(w http.ResponseWriter, r *http.Request) {
		id, aid := r.PathValue("activityId"), r.PathValue("actionId")
		if !validID(w, id) || !validID(w, aid) {
			return
		}
		query := r.URL.Query()
		limit, ok := pageLimit(query, 16000, 16000)
		base, err := activityBase(r)
		var offset int
		raw := query.Get("cursor")
		if raw != "" && (!parseCursor(raw, &offset) || offset <= 0) {
			writeError(w, 400, "invalid_cursor")
			return
		}
		if !ok || err != nil {
			a.failActivity(w, r, recorderr.ErrInvalid)
			return
		}
		out, err := store.ActivityReport(r.Context(), id, aid, offset, base)
		if err != nil {
			a.failActivity(w, r, err)
			return
		}
		var next string
		if chunk := []rune(out.Text); len(chunk) > limit {
			out.Text = string(chunk[:limit])
			next = pageCursor(offset + limit)
		} else if out.Next != nil {
			next = pageCursor(*out.Next)
		}
		writeJSON(w, 200, ActivityReport{ActivityAction(out.Action), out.Text, next, out.Seq})
	})
	mux.HandleFunc("POST /api/v1/activity/{activityId}/status", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("activityId")
		if !validID(w, id) {
			return
		}
		var in struct {
			Status string `json:"status"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if in.Status != "stop" {
			a.failActivity(w, r, recorderr.ErrInvalid)
			return
		}
		if err := store.StopActivity(r.Context(), id); err != nil {
			a.failActivity(w, r, err)
			return
		}
		out, err := store.Activity(r.Context(), id)
		if err != nil {
			a.failActivity(w, r, err)
			return
		}
		writeJSON(w, 200, activityRecord(out))
	})
	mux.HandleFunc("GET /api/v1/activity/events", func(w http.ResponseWriter, r *http.Request) {
		after, err := cursor(r)
		if err != nil {
			a.failActivity(w, r, recorderr.ErrInvalid)
			return
		}
		initial := a.watchEvents()
		first, err := store.ActivityEvents(r.Context(), after)
		if err != nil {
			a.failActivity(w, r, err)
			return
		}
		if a.incoming != nil && r.Method == http.MethodGet && r.URL.Query().Get("voice") == "1" {
			defer a.incoming.Listen()()
		}
		var deadline func(context.Context) (time.Time, error)
		if source, ok := store.(interface {
			NextActivityExpiry(context.Context) (time.Time, error)
		}); ok {
			deadline = source.NextActivityExpiry
		}
		streamEvents(a.httpCore, w, r, "", deadline, func(ctx context.Context, seq int64) ([]ActivityUpdate, error) {
			// A commit between initial validation and stream subscription
			// invalidates the prefetched page.
			select {
			case <-initial:
				first = nil
			default:
			}
			if first != nil {
				page := first
				first = nil
				return activityUpdates(page), nil
			}
			rows, err := store.ActivityEvents(ctx, seq)
			return activityUpdates(rows), err
		}, func(u ActivityUpdate) int64 { return u.Seq })
	})
}
