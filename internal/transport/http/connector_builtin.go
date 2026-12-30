package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	apiport "github.com/dearsprout/sprout/internal/features/connectors/api"
)

func (a *connectorRoutes) registerBuiltins(mux *http.ServeMux) {
	driver, ok := a.connectors.(apiport.Builtins)
	if !ok {
		return
	}
	respondConnection := func(w http.ResponseWriter, r *http.Request, row any, err error, changed bool) {
		w.Header().Set("Cache-Control", "no-store")
		switch {
		case errors.Is(err, apiport.ErrCredentialRejected):
			writeJSON(w, 422, map[string]string{"error": err.Error(), "code": "credential_rejected"})
		case errors.Is(err, apiport.ErrMusicRuntime):
			writeJSON(w, 503, map[string]string{"error": apiport.ErrMusicRuntime.Error(), "code": "provider_unreachable"})
		case errors.Is(err, apiport.ErrProviderUnreachable):
			writeJSON(w, 503, map[string]string{"error": apiport.ErrProviderUnreachable.Error(), "code": "provider_unreachable"})
		default:
			if err == nil && changed {
				a.connectorUpdates.publish()
			}
			a.writeConnectorResponse(w, r, row, err)
		}
	}
	mux.HandleFunc("PUT /api/v1/connectors/{id}/credential", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.RawQuery != "" {
			writeError(w, 400, "请在表单中填写连接资料")
			return
		}
		var in apiport.CredentialInput
		if code, msg := decodeBody(w, r, &in, 16<<10, true); code != 0 {
			writeError(w, code, msg)
			return
		}
		row, err := driver.SetCredential(r.Context(), r.PathValue("id"), in)
		respondConnection(w, r, row, err, true)
	})
	mux.HandleFunc("POST /api/v1/connectors/{id}/sign-in", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			writeError(w, 400, "请重新开始登录")
			return
		}
		row, err := driver.StartSignIn(r.Context(), r.PathValue("id"))
		respondConnection(w, r, row, err, false)
	})
	mux.HandleFunc("GET /api/v1/connectors/{id}/sign-in/{signInId}", func(w http.ResponseWriter, r *http.Request) {
		row, err := driver.SignInStatus(r.Context(), r.PathValue("id"), r.PathValue("signInId"))
		respondConnection(w, r, row, err, row.State == "connected")
	})
	mux.HandleFunc("DELETE /api/v1/connectors/{id}/sign-in/{signInId}", func(w http.ResponseWriter, r *http.Request) {
		row, err := driver.CancelSignIn(r.Context(), r.PathValue("id"), r.PathValue("signInId"))
		respondConnection(w, r, row, err, false)
	})
	store, ok := a.iosAlarmStore, a.iosAlarmStore != nil
	if !ok {
		return
	}
	handle := func(method, path string, fn func(http.ResponseWriter, *http.Request, string)) {
		mux.HandleFunc(method+" /api/v1/ios/installations/{installation}"+path, func(w http.ResponseWriter, r *http.Request) {
			id := strings.ToLower(r.PathValue("installation"))
			if !a.verifyInstallation(w, r, store, id) {
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			fn(w, r, id)
		})
	}
	respond := func(w http.ResponseWriter, r *http.Request, data any, err error) {
		switch {
		case errors.Is(err, apiport.ErrDeviceConflict):
			writeError(w, 409, apiport.ErrDeviceConflict.Error())
		case errors.Is(err, apiport.ErrInvalidInvocation):
			writeError(w, 400, "请检查手机提交的数据")
		case err == nil && data == nil:
			w.WriteHeader(http.StatusNoContent)
		default:
			a.writeConnectorResponse(w, r, data, err)
		}
	}
	handle("GET", "/capabilities", func(w http.ResponseWriter, r *http.Request, id string) {
		rows, err := driver.DeviceCapabilities(r.Context(), id)
		respond(w, r, nonnil(rows), err)
	})
	handle("PUT", "/capabilities/{capability}", func(w http.ResponseWriter, r *http.Request, id string) {
		var in struct {
			Authorization string `json:"authorization"`
			Enabled       *bool  `json:"enabled"`
		}
		if !readStrictJSON(w, r, &in) {
			return
		}
		if in.Enabled == nil {
			writeError(w, 400, "缺少启用状态")
			return
		}
		row, err := driver.PutDeviceCapability(r.Context(), apiport.DeviceCapability{Installation: id, Capability: r.PathValue("capability"), Authorization: in.Authorization, Enabled: *in.Enabled})
		if err == nil {
			a.connectorUpdates.publish()
		}
		respond(w, r, row, err)
	})
	handle("PUT", "/capabilities/{capability}/snapshot", func(w http.ResponseWriter, r *http.Request, id string) {
		var raw json.RawMessage
		if code, msg := decodeJSONLimit(w, r, &raw, 2<<20); code != 0 {
			writeError(w, code, msg)
			return
		}
		synced, err := driver.PutDeviceSnapshot(r.Context(), id, r.PathValue("capability"), raw)
		if err == nil {
			a.connectorUpdates.publish()
		}
		respond(w, r, map[string]time.Time{"syncedAt": synced}, err)
	})
	handle("GET", "/device-requests", func(w http.ResponseWriter, r *http.Request, id string) {
		wait := 0
		if raw := r.URL.Query().Get("wait"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 {
				writeError(w, 400, "等待秒数无效")
				return
			}
			wait = min(n, 25)
		}
		rows, err := driver.PollDevice(r.Context(), id, time.Duration(wait)*time.Second)
		respond(w, r, nonnil(rows), err)
	})
	handle("PUT", "/device-requests/{id}/result", func(w http.ResponseWriter, r *http.Request, id string) {
		var in apiport.DeviceResult
		if code, msg := decodeJSONLimit(w, r, &in, 512<<10); code != 0 {
			writeError(w, code, msg)
			return
		}
		respond(w, r, nil, driver.CompleteDevice(id, strings.ToLower(r.PathValue("id")), in))
	})
}
