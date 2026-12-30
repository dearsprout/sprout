package http

import (
	"context"
	"errors"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	permissions "github.com/dearsprout/sprout/internal/features/permissions/api"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

const connectorPermissionsUnavailable = "connector_permissions_unavailable"

func (a *permissionsRoutes) registerPermissions(mux *http.ServeMux) {
	a.registerBrowserGrants(mux)
	store := a.permissions
	if store == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/permissions", func(w http.ResponseWriter, r *http.Request) {
		snapshot, err := store.PermissionSnapshot(r.Context())
		if err != nil {
			a.failPermission(w, r, err)
			return
		}
		for i, group := range snapshot.Groups {
			switch group.Category {
			case permissions.Connectors:
				snapshot.Groups[i] = a.connectorPermissionInventory(r.Context(), snapshot.Revision).Group
			case permissions.Exec:
				snapshot.Groups[i] = a.execPermissionGroup(group)
			}
		}
		snapshot.Groups = nonnil(snapshot.Groups)
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, snapshot)
	})
	mux.HandleFunc("GET /api/v1/permissions/{category}", func(w http.ResponseWriter, r *http.Request) {
		category := permissions.Category(r.PathValue("category"))
		if !category.Valid() {
			writeError(w, http.StatusNotFound, "unknown permission category")
			return
		}
		inventory, err := store.PermissionInventory(r.Context(), category)
		if err != nil {
			a.failPermission(w, r, err)
			return
		}
		if category == permissions.Exec {
			inventory.Group = a.execPermissionGroup(inventory.Group)
		}
		if category == permissions.Connectors {
			inventory = a.connectorPermissionInventory(r.Context(), inventory.Revision)
			if inventory.Reason == connectorPermissionsUnavailable {
				writeError(w, http.StatusServiceUnavailable, connectorPermissionsUnavailable)
				return
			}
		}
		inventory.Entries = nonnil(inventory.Entries)
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, inventory)
	})
	mux.HandleFunc("PATCH /api/v1/permissions/defaults", func(w http.ResponseWriter, r *http.Request) {
		var change permissions.DefaultsChange
		if !readStrictJSON(w, r, &change) {
			return
		}
		if !change.Valid() {
			writeError(w, http.StatusBadRequest, "invalid permission defaults or revision")
			return
		}
		if err := store.SetPermissionDefaults(r.Context(), change); err != nil {
			a.failPermission(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT /api/v1/permissions/exec", func(w http.ResponseWriter, r *http.Request) {
		var change permissions.RuleChange
		if !readStrictJSON(w, r, &change) {
			return
		}
		if !change.ValidExec() {
			writeError(w, http.StatusBadRequest, "expected ask or deny and a positive revision")
			return
		}
		if err := store.SetExecPermission(r.Context(), change); err != nil {
			a.failPermission(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT /api/v1/permissions/overrides/{site}", func(w http.ResponseWriter, r *http.Request) {
		site := r.PathValue("site")
		var change permissions.RuleChange
		if !validID(w, site) || !readStrictJSON(w, r, &change) {
			return
		}
		if !change.Valid() {
			writeError(w, http.StatusBadRequest, "invalid website permission or revision")
			return
		}
		if err := store.SetWebsitePermission(r.Context(), site, change); err != nil {
			a.failPermission(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	if dynamicStore := a.dynamicPermissions; dynamicStore != nil {
		apply := func(w http.ResponseWriter, r *http.Request) {
			appID, scheduleID := r.PathValue("app"), r.PathValue("schedule")
			var change permissions.RuleChange
			if !validID(w, appID) || !readStrictJSON(w, r, &change) {
				return
			}
			if !change.ValidPublicSearch() || (scheduleID != "" && !dynamicdata.ValidScheduleID(scheduleID)) {
				writeError(w, http.StatusBadRequest, "invalid public search permission or revision")
				return
			}
			if err := dynamicStore.SetDynamicPublicSearchPermission(r.Context(), appID, scheduleID, change); err != nil {
				a.failPermission(w, r, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}
		mux.HandleFunc("PUT /api/v1/permissions/apps/{app}/public-search", apply)
		mux.HandleFunc("PUT /api/v1/permissions/tasks/{app}/{schedule}/public-search", apply)
	}
	mux.HandleFunc("POST /api/v1/permissions/reset", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Revision int64 `json:"revision"`
		}
		if !readStrictJSON(w, r, &input) {
			return
		}
		if input.Revision < 1 {
			writeError(w, http.StatusBadRequest, "a positive policy revision is required")
			return
		}
		if err := store.ResetPermissionPolicy(r.Context(), input.Revision); err != nil {
			a.failPermission(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/v1/approvals", func(w http.ResponseWriter, r *http.Request) {
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid approval query")
			return
		}
		for key, values := range query {
			if len(values) != 1 || key != "sessionId" && key != "cursor" && key != "limit" {
				writeError(w, http.StatusBadRequest, "invalid approval query")
				return
			}
		}
		session, before, limit := query.Get("sessionId"), query.Get("cursor"), 30
		if query.Has("sessionId") && !validID(w, session) {
			return
		}
		if len(before) > 512 || !utf8.ValidString(before) || strings.ContainsFunc(before, unicode.IsControl) {
			writeError(w, http.StatusBadRequest, "invalid_cursor")
			return
		}
		if query.Has("limit") {
			limit, err = strconv.Atoi(query.Get("limit"))
			if err != nil || limit < 1 || limit > 100 {
				writeError(w, http.StatusBadRequest, "limit must be between 1 and 100")
				return
			}
		}
		list, err := store.Approvals(r.Context(), session, before, limit)
		if err != nil {
			a.failPermission(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		list.Pending, list.Recent = nonnil(list.Pending), nonnil(list.Recent)
		writeJSON(w, http.StatusOK, list)
	})
	mux.HandleFunc("POST /api/v1/approvals/{id}/decision", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var input permissions.Decision
		if !validID(w, id) || !readStrictJSON(w, r, &input) || !validID(w, input.SessionID) {
			return
		}
		if input.Revision < 1 || !permissions.ValidDecision(input.Decision) {
			writeError(w, http.StatusBadRequest, "a positive approval revision and a supported decision are required")
			return
		}
		approval, err := store.DecideApproval(r.Context(), id, input)
		if err != nil {
			a.failPermission(w, r, err)
			return
		}
		approval.AllowedDecisions = nonnil(approval.AllowedDecisions)
		writeJSON(w, http.StatusOK, approval)
	})
}

// The policy persists across restarts even if this generation couldn't open the host.
func (a *permissionsRoutes) execPermissionGroup(group permissions.Group) permissions.Group {
	if !a.execAvailable {
		group.Available, group.Editable = false, false
		group.Reason = "no_registered_executor"
	}
	return group
}

func (a *permissionsRoutes) connectorPermissionInventory(ctx context.Context, revision int64) permissions.Inventory {
	result := permissions.Inventory{Revision: revision, Group: permissions.Group{Category: permissions.Connectors}}
	if a.connectors == nil {
		result.Reason = "no_registered_executor"
		return result
	}
	inventory, err := a.connectors.MethodPermissionInventory(ctx)
	if err != nil {
		result.Reason = connectorPermissionsUnavailable
		return result
	}
	if !inventory.Available {
		result.Reason = "no_registered_executor"
		return result
	}
	result.Available = true
	result.ItemCount = len(inventory.Owners)
	for _, owner := range inventory.Owners {
		result.Entries = append(result.Entries, permissions.Entry{ID: owner.ID, Title: owner.Title})
		result.PermissionCount += owner.Overrides
		result.Editable = result.Editable || owner.Editable
	}
	return result
}

func (a *permissionsRoutes) failPermission(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, recorderr.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid permission request")
	case errors.Is(err, recorderr.ErrConflict), errors.Is(err, recorderr.ErrNotFound),
		errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		a.fail(w, r, err)
	default:
		a.logger.ErrorContext(r.Context(), "permission state unavailable", "method", r.Method, "route", r.Pattern, telemetry.FailureAt("permissions.request", err))
		writeError(w, http.StatusServiceUnavailable, "permission state unavailable")
	}
}
