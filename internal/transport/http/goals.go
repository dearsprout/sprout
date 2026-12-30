package http

import (
	"context"
	"net/http"
	"strconv"
	"time"

	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func (a *goalRoutes) goals(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if !validID(w, sessionID) {
		return
	}
	items, err := a.store.Goals(r.Context(), sessionID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, nonnil(items))
}

func (a *goalRoutes) goalSnapshot(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if !validID(w, sessionID) {
		return
	}
	snapshot, err := a.store.GoalSnapshot(r.Context(), sessionID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

func (a *goalRoutes) createGoal(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if !validID(w, sessionID) {
		return
	}
	var input goalsdata.Creation
	if !readJSON(w, r, &input) || (input.ID != "" && !validID(w, input.ID)) {
		return
	}
	if input.ParentGoalID != "" && !validID(w, input.ParentGoalID) {
		return
	}
	item, err := a.store.CreateGoal(r.Context(), sessionID, input)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

type goalTreeStore interface {
	DeleteGoal(context.Context, string, string, int64) error
	AddGoalSubgoal(context.Context, workdata.Work, goalsdata.Creation) (goalsdata.Goal, error)
}

func (a *goalRoutes) registerGoalDeletion(mux *http.ServeMux) {
	store, ok := a.store.(goalTreeStore)
	if !ok {
		return
	}
	mux.HandleFunc("DELETE /api/v1/sessions/{id}/goals/{goal}", func(w http.ResponseWriter, r *http.Request) {
		sessionID, goalID := r.PathValue("id"), r.PathValue("goal")
		if !validID(w, sessionID) || !validID(w, goalID) {
			return
		}
		query := r.URL.Query()
		revision, err := strconv.ParseInt(query.Get("revision"), 10, 64)
		if len(query["revision"]) != 1 || err != nil || revision <= 0 {
			writeError(w, http.StatusBadRequest, "a positive goal revision is required")
			return
		}
		if err := store.DeleteGoal(r.Context(), sessionID, goalID, revision); err != nil {
			a.fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func (a *goalRoutes) updateGoal(w http.ResponseWriter, r *http.Request) {
	sessionID, goalID := r.PathValue("id"), r.PathValue("goal")
	if !validID(w, sessionID) || !validID(w, goalID) {
		return
	}
	var change goalsdata.Change
	if !readJSON(w, r, &change) {
		return
	}
	item, err := a.store.UpdateGoal(r.Context(), sessionID, goalID, change)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

type goalEntry struct {
	ID    string    `json:"id"`
	Kind  string    `json:"kind"`
	Title string    `json:"title,omitempty"`
	Body  string    `json:"body"`
	At    time.Time `json:"createdAt"`
}

func (a *goalRoutes) goalEntries(w http.ResponseWriter, r *http.Request) {
	sessionID, goalID := r.PathValue("id"), r.PathValue("goal")
	if !validID(w, sessionID) || !validID(w, goalID) {
		return
	}
	query := r.URL.Query()
	limit, ok := pageLimit(query, goalsdata.PageSize, goalsdata.PageSize)
	if !ok {
		writeError(w, 400, "invalid goal progress limit")
		return
	}
	var cursor *goalsdata.Cursor
	if raw := query.Get("cursor"); raw != "" {
		cursor = new(goalsdata.Cursor)
		if !parseCursor(raw, cursor) || cursor.At.IsZero() || !isID(cursor.ID) {
			writeError(w, 400, "invalid_cursor")
			return
		}
	}
	items, err := a.store.GoalEntries(r.Context(), sessionID, goalID, cursor)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	var next string
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		next = pageCursor(goalsdata.Cursor{At: last.At, ID: last.ID})
	}
	entries := make([]goalEntry, len(items))
	for i, v := range items {
		entries[i] = goalEntry(v)
	}
	writeJSON(w, http.StatusOK, struct {
		Entries    []goalEntry `json:"entries"`
		NextCursor string      `json:"nextCursor,omitempty"`
	}{entries, next})
}
