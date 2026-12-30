package http

import (
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"

	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
)

type dynamicAppStore interface {
	DynamicPublication(context.Context, string) (dynamicdata.Publication, error)
	DynamicResource(context.Context, string, string) (string, error)
	QueryDynamicApp(context.Context, string, string, dynamicdata.Call) (dynamicdata.Reply, error)
	ActOnDynamicApp(context.Context, string, string, dynamicdata.Call) (dynamicdata.Reply, bool, error)
}

func (a *appRoutes) registerDynamicApps(mux *http.ServeMux) {
	store, ok := a.store.(dynamicAppStore)
	if !ok {
		return
	}
	const route = "/api/v1/apps/{id}/dynamic"
	mux.HandleFunc("GET "+route, func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !validID(w, id) {
			return
		}
		publication, err := store.DynamicPublication(r.Context(), id)
		if err != nil {
			a.failDynamicApp(w, r, err)
			return
		}
		a.writeDynamicPublication(w, r, publication)
	})
	mux.HandleFunc("GET "+route+"/{version}/resources/"+dynamicdata.Entry, func(w http.ResponseWriter, r *http.Request) {
		id, version, ok := dynamicAppRoute(w, r)
		if !ok {
			return
		}
		body, err := store.DynamicResource(r.Context(), id, version)
		if err != nil {
			a.failDynamicApp(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="index.html"`)
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	})
	mux.HandleFunc("POST "+route+"/{version}/queries", func(w http.ResponseWriter, r *http.Request) {
		id, version, ok := dynamicAppRoute(w, r)
		var request struct {
			Query string          `json:"query"`
			Args  json.RawMessage `json:"args"`
		}
		if !ok || !readJSON(w, r, &request) {
			return
		}
		reply, err := store.QueryDynamicApp(r.Context(), id, version, dynamicdata.Call{Name: request.Query, Args: request.Args})
		if err != nil {
			a.failDynamicApp(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, reply)
	})
	mux.HandleFunc("POST "+route+"/{version}/actions", func(w http.ResponseWriter, r *http.Request) {
		id, version, ok := dynamicAppRoute(w, r)
		var request struct {
			Action string          `json:"action"`
			Args   json.RawMessage `json:"args"`
			CallID string          `json:"actionCallId"`
		}
		if !ok || !readJSON(w, r, &request) {
			return
		}
		reply, created, err := store.ActOnDynamicApp(r.Context(), id, version, dynamicdata.Call{
			Name: request.Action, Args: request.Args, ID: request.CallID,
		})
		if err != nil {
			a.failDynamicApp(w, r, err)
			return
		}
		status := http.StatusOK
		if created {
			status = http.StatusCreated
		}
		writeJSON(w, status, reply)
	})
}

func (a *appRoutes) writeDynamicPublication(w http.ResponseWriter, r *http.Request, publication dynamicdata.Publication) {
	response := struct {
		dynamicdata.Publication
		Icon *chatdata.AppIcon `json:"icon"`
	}{Publication: publication}
	b := appBatch{}
	b.add(publication.AppID, &response.Icon)
	a.writeApps(w, r, http.StatusOK, &response, b)
}

func dynamicAppRoute(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	id, version := r.PathValue("id"), r.PathValue("version")
	if !validID(w, id) {
		return "", "", false
	}
	if !dynamicdata.ValidVersion(version) {
		writeError(w, http.StatusNotFound, "record not found")
		return "", "", false
	}
	return id, version, true
}

func (a *appRoutes) failDynamicApp(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "app_action_timeout")
	case errors.Is(err, dynamicdata.ErrPublicSearchDenied):
		writeError(w, http.StatusForbidden, dynamicdata.ErrPublicSearchDenied.Error())
	case errors.Is(err, dynamicdata.ErrTaskForbidden):
		writeError(w, http.StatusForbidden, dynamicdata.ErrTaskForbidden.Error())
	case errors.Is(err, dynamicdata.ErrCapabilityForbidden):
		writeError(w, http.StatusForbidden, dynamicdata.ErrCapabilityForbidden.Error())
	case errors.Is(err, dynamicdata.ErrPublicationChanged):
		writeError(w, http.StatusConflict, dynamicdata.ErrPublicationChanged.Error())
	case errors.Is(err, dynamicdata.ErrStateChanged):
		writeError(w, http.StatusConflict, dynamicdata.ErrStateChanged.Error())
	case errors.Is(err, dynamicdata.ErrActionIDConflict):
		writeError(w, http.StatusConflict, dynamicdata.ErrActionIDConflict.Error())
	case errors.Is(err, dynamicdata.ErrOperationMissing):
		writeError(w, http.StatusNotFound, dynamicdata.ErrOperationMissing.Error())
	case errors.Is(err, dynamicdata.ErrRuntimeBusy):
		writeError(w, http.StatusServiceUnavailable, dynamicdata.ErrRuntimeBusy.Error())
	case errors.Is(err, dynamicdata.ErrOperationFailed):
		writeError(w, http.StatusUnprocessableEntity, dynamicdata.ErrOperationFailed.Error())
	default:
		a.fail(w, r, err)
	}
}
