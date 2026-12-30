package http

import (
	alarmsdata "github.com/dearsprout/sprout/internal/features/alarms/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	browsercontract "github.com/dearsprout/sprout/internal/features/browser/api/window"
	networkcontract "github.com/dearsprout/sprout/internal/shared/network"

	"errors"

	"net/http"
	"reflect"
	"strconv"
	"strings"
)

func (a *browserRoutes) registerBrowser(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/sessions/{id}/browser-runs", a.browserRuns)
	mux.HandleFunc("POST /api/v1/sessions/{id}/browser-runs", a.openBrowserRun)
	mux.HandleFunc("GET /api/v1/sessions/{id}/browser-runs/{run}", a.browserRun)
	mux.HandleFunc("GET /api/v1/sessions/{id}/browser-runs/{run}/preview", a.browserPreview)
	mux.HandleFunc("POST /api/v1/sessions/{id}/browser-runs/{run}/actions", a.browserAction)
	a.registerBrowserStreams(mux)
	a.registerBrowserDevices(mux)
}

func (a *browserRoutes) openBrowserRun(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("id")
	if !validID(w, session) {
		return
	}
	var input struct {
		ID       string `json:"id"`
		Runtime  string `json:"runtime,omitempty"`
		DeviceID string `json:"deviceId,omitempty"`
	}
	if !readJSON(w, r, &input) || !validID(w, input.ID) {
		return
	}
	var result browsercontract.Result
	var created bool
	var err error
	switch {
	case input.Runtime == "device" && alarmsdata.ValidID(input.DeviceID):
		result, created, err = a.browser.OpenDevice(r.Context(), session, input.ID, strings.ToLower(input.DeviceID))
	case (input.Runtime == "" || input.Runtime == "cloud") && input.DeviceID == "":
		if !a.browser.Available() {
			writeError(w, http.StatusServiceUnavailable, "browser is not configured")
			return
		}
		result, created, err = a.browser.OpenManual(r.Context(), session, input.ID)
	default:
		a.browserError(w, r, browsercontract.ErrInvalid)
		return
	}
	if err != nil {
		a.browserError(w, r, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, browserResponse(result))
}

func (a *browserRoutes) browserRuns(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("id")
	if !validID(w, session) {
		return
	}
	result, err := a.browser.List(r.Context(), session)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (a *browserRoutes) browserRun(w http.ResponseWriter, r *http.Request) {
	session, run := r.PathValue("id"), r.PathValue("run")
	if !validID(w, session) || !validID(w, run) {
		return
	}
	result, err := a.browser.Get(r.Context(), session, run)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (a *browserRoutes) browserPreview(w http.ResponseWriter, r *http.Request) {
	session, run := r.PathValue("id"), r.PathValue("run")
	if !validID(w, session) || !validID(w, run) {
		return
	}
	var viewer string
	query := r.URL.Query()
	if query.Has("interactive") {
		if query.Get("interactive") != "1" {
			writeError(w, http.StatusBadRequest, "invalid interactive preview parameter")
			return
		}
		viewer = query.Get("viewerId")
		if viewer == "" {
			viewer = "default"
		}
		if !isID(viewer) || len(viewer) > 128 {
			writeError(w, http.StatusBadRequest, "invalid viewer ID")
			return
		}
	}
	preview, err := a.browser.Preview(r.Context(), session, run, viewer)
	if err != nil {
		a.browserError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, no-store")
	if viewer != "" && preview.Width > 0 && preview.Height > 0 {
		w.Header().Set("X-Sprout-Frame-Width", strconv.Itoa(preview.Width))
		w.Header().Set("X-Sprout-Frame-Height", strconv.Itoa(preview.Height))
	}
	if preview.FrameID != "" {
		w.Header().Set("X-Sprout-Frame-Id", preview.FrameID)
	}
	_, _ = w.Write(preview.PNG)
}

func (a *browserRoutes) browserAction(w http.ResponseWriter, r *http.Request) {
	session, run := r.PathValue("id"), r.PathValue("run")
	if !validID(w, session) || !validID(w, run) {
		return
	}
	var input browsercontract.Action
	if !readJSON(w, r, &input) {
		return
	}
	if input.Kind == "stop_task" {
		a.stopBrowserTask(w, r, session, run, input)
		return
	}
	result, err := a.browser.Act(r.Context(), session, run, browsercontract.User, input)
	if err != nil {
		a.browserError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, browserResponse(result))
}

func (a *browserRoutes) stopBrowserTask(w http.ResponseWriter, r *http.Request, session, id string, input browsercontract.Action) {
	if input.Revision < 1 || !reflect.DeepEqual(input, browsercontract.Action{Kind: "stop_task", Revision: input.Revision}) {
		a.browserError(w, r, browsercontract.ErrInvalid)
		return
	}
	run, err := a.browser.Get(r.Context(), session, id)
	if err != nil {
		a.browserError(w, r, err)
		return
	}
	if run.WorkID == "" {
		a.browserError(w, r, browsercontract.ErrInvalid)
		return
	}
	if run.Revision != input.Revision {
		a.browserError(w, r, recorderr.ErrConflict)
		return
	}
	if err := a.store.CancelWork(r.Context(), run.WorkID); err != nil {
		a.fail(w, r, err)
		return
	}
	run, err = a.browser.Get(r.Context(), session, id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, browserResponse(browsercontract.Result{Run: run}))
}

func (a *browserRoutes) browserError(w http.ResponseWriter, r *http.Request, err error) {
	var status int
	var message string
	switch {
	case errors.Is(err, browsercontract.ErrWindowEnded):
		status, message = http.StatusGone, "browser window has ended"
	case errors.Is(err, browsercontract.ErrOutcomeUnknown):
		status, message = http.StatusConflict, "the action may have been applied; inspect the page before retrying"
	case errors.Is(err, browsercontract.ErrInvalid):
		status, message = http.StatusBadRequest, "invalid browser action"
	case errors.Is(err, networkcontract.ErrAddressBlocked):
		status, message = http.StatusForbidden, "destination address blocked"
	case errors.Is(err, networkcontract.ErrDNS), errors.Is(err, networkcontract.ErrProxy):
		status, message = http.StatusServiceUnavailable, "configured outbound network unavailable"
	case errors.Is(err, browsercontract.ErrBlocked):
		status, message = http.StatusForbidden, "destination or action blocked"
	case errors.Is(err, browsercontract.ErrNetworkUnavailable):
		status, message = http.StatusServiceUnavailable, "browser network validation is temporarily unavailable"
	case errors.Is(err, browsercontract.ErrPreviewUnavailable):
		status, message = http.StatusServiceUnavailable, "browser preview is temporarily unavailable"
	case errors.Is(err, browsercontract.ErrUnavailable):
		status, message = http.StatusConflict, "browser window is no longer available"
	case errors.Is(err, browsercontract.ErrDeviceOffline):
		status, message = http.StatusConflict, "the selected browser device is offline"
	case errors.Is(err, browsercontract.ErrDevicePreview):
		status, message = http.StatusConflict, "open the browser on its device to view the page"
	case errors.Is(err, browsercontract.ErrBusy):
		status, message = http.StatusConflict, "browser is performing another action"
	case errors.Is(err, browsercontract.ErrCapacity):
		status, message = http.StatusConflict, "browser window capacity reached"
	case errors.Is(err, browsercontract.ErrHistory):
		status, message = http.StatusConflict, "no page in that direction"
	case errors.Is(err, browsercontract.ErrControl):
		status, message = http.StatusConflict, "browser is controlled by another operator"
	case errors.Is(err, browsercontract.ErrCovered), errors.Is(err, browsercontract.ErrNotVisible), errors.Is(err, browsercontract.ErrDisabled), errors.Is(err, browsercontract.ErrNotEditable), errors.Is(err, browsercontract.ErrMoving), errors.Is(err, browsercontract.ErrAmbiguous), errors.Is(err, browsercontract.ErrUnsupported):
		status, message = http.StatusConflict, "browser target is not actionable; inspect the current page"
	case errors.Is(err, browsercontract.ErrStale):
		status, message = http.StatusConflict, "refresh the current page references"
	case errors.Is(err, recorderr.ErrConflict):
		status, message = http.StatusConflict, "refresh browser state before sending an action"
	default:
		a.fail(w, r, err)
		return
	}
	code := browsercontract.ErrorCode(err)
	writeJSON(w, status, HTTPError{Code: code, Error: message})
}
