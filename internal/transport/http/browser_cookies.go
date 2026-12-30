package http

import (
	"errors"
	"net/http"
	"time"

	browserapi "github.com/dearsprout/sprout/internal/features/browser/api"
	browsercontract "github.com/dearsprout/sprout/internal/features/browser/api/window"
)

func (a *browserRoutes) registerBrowserCookies(mux *http.ServeMux) {
	const path = "/api/v1/browser/cookies"
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
		status := browserapi.CookieStatus{Reason: "browser_unavailable"}
		if a.browser != nil {
			status = a.browser.CookieStatus()
		}
		writeJSON(w, http.StatusOK, status)
	})
	mux.HandleFunc("DELETE "+path, func(w http.ResponseWriter, r *http.Request) {
		var err error = browsercontract.ErrUnavailable
		if a.browser != nil {
			err = a.browser.ClearCookies(r.Context())
		}
		switch {
		case errors.Is(err, browsercontract.ErrBusy):
			writeError(w, http.StatusConflict, "browser_active")
		case errors.Is(err, browsercontract.ErrUnavailable):
			writeError(w, http.StatusServiceUnavailable, "browser_unavailable")
		case err != nil:
			a.fail(w, r, err)
		default:
			writeJSON(w, http.StatusOK, struct {
				ClearedAt time.Time `json:"clearedAt"`
			}{time.Now().UTC()})
		}
	})
}
