package http

import (
	alarmsdata "github.com/dearsprout/sprout/internal/features/alarms/contract"

	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
)

const (
	installationIDHeader    = "X-Sprout-Installation-Id"
	installationTokenHeader = "X-Sprout-Installation-Token"
)

type iosAlarmStore interface {
	HasIOSInstallation(context.Context) (bool, error)
	RegisterIOSInstallation(context.Context, string, [32]byte, alarmsdata.Authorization) (alarmsdata.Installation, error)
	VerifyIOSInstallation(context.Context, string, [32]byte) error
	IOSAlarms(context.Context, string) ([]alarmsdata.Alarm, error)
	IOSAlarmCommands(context.Context, string) ([]alarmsdata.Command, error)
	ReceiptIOSAlarm(context.Context, string, string, alarmsdata.Receipt) (alarmsdata.Command, error)
}

func (a *deviceRoutes) registerIOSAlarms(mux *http.ServeMux) {
	store, ok := a.iosAlarmStore, a.iosAlarmStore != nil
	if !ok {
		return
	}
	const prefix = "/api/v1/ios/installations/{installation}"
	mux.HandleFunc("PUT "+prefix, func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("installation")
		digest, ok := installationDigest(w, r, id)
		if !ok {
			return
		}
		var input struct {
			Authorization alarmsdata.Authorization `json:"alarmKitAuthorization"`
		}
		if !readStrictJSON(w, r, &input) {
			return
		}
		registered, err := store.HasIOSInstallation(r.Context())
		if err != nil {
			a.fail(w, r, err)
			return
		}
		found, err := store.RegisterIOSInstallation(r.Context(), id, digest, input.Authorization)
		if err != nil {
			a.failInstallation(w, r, err)
			return
		}
		if !registered {
			a.connectorUpdates.publish()
		}
		writeJSON(w, http.StatusOK, found)
	})
	mux.HandleFunc("GET "+prefix+"/alarms", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("installation")
		if !a.verifyInstallation(w, r, store, id) {
			return
		}
		list, err := store.IOSAlarms(r.Context(), id)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, nonnil(list))
	})
	mux.HandleFunc("GET "+prefix+"/alarm-commands", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("installation")
		if !a.verifyInstallation(w, r, store, id) {
			return
		}
		list, err := store.IOSAlarmCommands(r.Context(), id)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, nonnil(list))
	})
	mux.HandleFunc("PUT "+prefix+"/alarm-commands/{command}/receipt", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("installation")
		if !a.verifyInstallation(w, r, store, id) {
			return
		}
		commandID := r.PathValue("command")
		if !alarmsdata.ValidID(commandID) {
			writeError(w, http.StatusBadRequest, "invalid alarm command ID")
			return
		}
		var receipt alarmsdata.Receipt
		if !readJSON(w, r, &receipt) {
			return
		}
		current, err := store.ReceiptIOSAlarm(r.Context(), id, commandID, receipt)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, current)
	})
}

func installationDigest(w http.ResponseWriter, r *http.Request, id string) ([32]byte, bool) {
	// Native URLSession requests have no browser Origin or fetch metadata.
	// The token authenticates installation continuity on the private instance.
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		writeError(w, http.StatusForbidden, "iOS installation routes require a native client")
		return [32]byte{}, false
	}
	h := r.Header.Values(installationTokenHeader)
	if !alarmsdata.ValidID(id) || len(h) != 1 || len(h[0]) != base64.RawURLEncoding.EncodedLen(32) {
		writeError(w, http.StatusUnauthorized, "invalid iOS installation")
		return [32]byte{}, false
	}
	token, err := base64.RawURLEncoding.Strict().DecodeString(h[0])
	if err != nil || len(token) != 32 || strings.ContainsAny(h[0], "\r\n") {
		writeError(w, http.StatusUnauthorized, "invalid iOS installation")
		return [32]byte{}, false
	}
	return sha256.Sum256(token), true
}

func (a *httpCore) verifyInstallation(w http.ResponseWriter, r *http.Request, store iosAlarmStore, id string) bool {
	digest, ok := installationDigest(w, r, id)
	if !ok {
		return false
	}
	if err := store.VerifyIOSInstallation(r.Context(), id, digest); err != nil {
		a.failInstallation(w, r, err)
		return false
	}
	return true
}

func (a *httpCore) failInstallation(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, alarmsdata.ErrInstallation) {
		writeError(w, http.StatusUnauthorized, "invalid iOS installation")
		return
	}
	a.fail(w, r, err)
}

func (a *deviceRoutes) messageInstallation(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.Header.Values(installationIDHeader)
	token := r.Header.Values(installationTokenHeader)
	if len(id)+len(token) == 0 {
		return "", true
	}
	if len(id) != 1 {
		writeError(w, http.StatusUnauthorized, "invalid iOS installation")
		return "", false
	}
	store, ok := a.iosAlarmStore, a.iosAlarmStore != nil
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "iOS installation store unavailable")
		return "", false
	}
	if !a.verifyInstallation(w, r, store, id[0]) {
		return "", false
	}
	return strings.ToLower(id[0]), true
}
