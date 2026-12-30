package http

import (
	"net/http"
)

func (a *permissionsRoutes) registerBrowserGrants(mux *http.ServeMux) {
	store := a.browserGrants
	if store == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/permissions/browser-grants", func(w http.ResponseWriter, r *http.Request) {
		session := r.URL.Query().Get("sessionId")
		if !validID(w, session) {
			return
		}
		result, err := store.BrowserGrants(r.Context(), session)
		if err != nil {
			a.failPermission(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("DELETE /api/v1/permissions/browser-grants/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			SessionID string `json:"sessionId"`
			Revision  int64  `json:"revision"`
		}
		if !readStrictJSON(w, r, &in) || !validID(w, in.SessionID) || !validID(w, r.PathValue("id")) {
			return
		}
		if err := store.RevokeBrowserGrant(r.Context(), in.SessionID, r.PathValue("id"), in.Revision); err != nil {
			a.failPermission(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
