package http

import (
	"context"
	"net/http"
	"strconv"

	browser "github.com/dearsprout/sprout/internal/features/browser/api"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
)

type browserPort interface {
	CancelWork(context.Context, string) error
}

type browserHistoryPort interface {
	BrowserHistory(context.Context, string, int) (browserdata.BrowserHistory, error)
}

type browserRoutes struct {
	*httpCore
	store   browserPort
	browser browser.Windows
}

func (a *browserRoutes) register(mux *http.ServeMux) {
	if store, ok := a.store.(browserHistoryPort); ok {
		mux.HandleFunc("GET /api/v1/browser/runs", func(w http.ResponseWriter, r *http.Request) {
			query := r.URL.Query()
			limit := 100
			if query.Has("limit") {
				var err error
				limit, err = strconv.Atoi(query.Get("limit"))
				if err != nil || limit < 1 || limit > 100 {
					writeError(w, http.StatusBadRequest, "limit must be between 1 and 100")
					return
				}
			}
			result, err := store.BrowserHistory(r.Context(), query.Get("cursor"), limit)
			if err != nil {
				a.fail(w, r, err)
				return
			}
			if a.browser != nil {
				result.Available, result.CanCreate = a.browser.DirectoryAvailability()
			}
			result.Runs = nonnil(result.Runs)
			w.Header().Set("Cache-Control", "private, no-store")
			writeJSON(w, http.StatusOK, result)
		})
	}
	a.registerBrowserCookies(mux)
	if a.browser != nil {
		a.registerBrowser(mux)
	}
}
