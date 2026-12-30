package http

import (
	usercontextdata "github.com/dearsprout/sprout/internal/features/usercontext/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"context"
	"errors"
	"net/http"
)

type userTimeZoneStore interface {
	UserTimeZone(context.Context) (usercontextdata.TimeZone, error)
	SetUserTimeZone(context.Context, string, int64) (usercontextdata.TimeZone, error)
}

func (a *httpCore) registerUserTimeZone(mux *http.ServeMux, store userTimeZoneStore) {
	if store == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/user/time-zone", func(w http.ResponseWriter, r *http.Request) {
		value, err := store.UserTimeZone(r.Context())
		if err != nil {
			a.fail(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, value)
	})
	mux.HandleFunc("PUT /api/v1/user/time-zone", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			TimeZone string `json:"timeZone"`
			Revision *int64 `json:"revision"`
		}
		if !readJSON(w, r, &input) {
			return
		}
		if input.Revision == nil {
			writeError(w, http.StatusBadRequest, "revision_required")
			return
		}
		value, err := store.SetUserTimeZone(r.Context(), input.TimeZone, *input.Revision)
		if errors.Is(err, recorderr.ErrConflict) {
			writeJSON(w, http.StatusConflict, HTTPError{Code: "revision_conflict", Error: errorText("revision_conflict"), Current: &value})
			return
		}
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, value)
	})
}
