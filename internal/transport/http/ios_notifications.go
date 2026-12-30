package http

import (
	alarmsdata "github.com/dearsprout/sprout/internal/features/alarms/contract"
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"

	"context"
	"encoding/hex"
	"encoding/json"

	"net/http"
)

type iosNotificationStore interface {
	VerifyIOSInstallation(context.Context, string, [32]byte) error
	IOSNotificationSettings(context.Context, string) (notificationsdata.Settings, error)
	SetIOSNotificationSettings(context.Context, string, notificationsdata.SettingsChange) (notificationsdata.Settings, error)
	IOSNotificationPresence(context.Context, string, bool) error
	IOSNotificationTarget(context.Context, string, string) (notificationsdata.Target, error)
}

func (a *deviceRoutes) registerIOSNotifications(mux *http.ServeMux, providerConfigured bool) {
	store, ok := a.iosNotificationStore, a.iosNotificationStore != nil
	if !ok {
		return
	}
	view := func(w http.ResponseWriter, settings notificationsdata.Settings) {
		writeJSON(w, http.StatusOK, struct {
			notificationsdata.Settings
			ProviderConfigured bool `json:"providerConfigured"`
		}{settings, providerConfigured})
	}
	handle := func(fn func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("installation")
			if id == "" {
				headers := r.Header.Values(installationIDHeader)
				if len(headers) != 1 {
					writeError(w, http.StatusUnauthorized, "invalid iOS installation")
					return
				}
				id = headers[0]
			}
			digest, ok := installationDigest(w, r, id)
			if !ok {
				return
			}
			if err := store.VerifyIOSInstallation(r.Context(), id, digest); err != nil {
				a.failInstallation(w, r, err)
				return
			}
			fn(w, r, id)
		}
	}

	if voip, ok := store.(interface {
		SetVoIPToken(context.Context, string, []byte) error
	}); ok {
		mux.HandleFunc("PUT /api/v1/ios/installations/{installation}/voip-token", handle(func(w http.ResponseWriter, r *http.Request, id string) {
			var in struct {
				DeviceToken json.RawMessage `json:"deviceToken"`
			}
			if !readStrictJSON(w, r, &in) {
				return
			}
			token, ok := decodeDeviceToken(w, in.DeviceToken)
			if !ok {
				return
			}
			if err := voip.SetVoIPToken(r.Context(), id, token); err != nil {
				a.fail(w, r, err)
				return
			}
			writeJSON(w, http.StatusOK, struct {
				TokenRegistered    bool `json:"tokenRegistered"`
				ProviderConfigured bool `json:"providerConfigured"`
			}{token != nil, providerConfigured})
		}))
	}
	const path = "/api/v1/ios/installations/{installation}/notifications"
	mux.HandleFunc("GET "+path, handle(func(w http.ResponseWriter, r *http.Request, id string) {
		settings, err := store.IOSNotificationSettings(r.Context(), id)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		view(w, settings)
	}))
	mux.HandleFunc("PATCH "+path, handle(func(w http.ResponseWriter, r *http.Request, id string) {
		var in struct {
			Enabled       *bool                            `json:"enabled"`
			Authorization *notificationsdata.Authorization `json:"authorization"`
			DeviceToken   json.RawMessage                  `json:"deviceToken"`
		}
		if !readStrictJSON(w, r, &in) {
			return
		}
		change := notificationsdata.SettingsChange{Enabled: in.Enabled, Authorization: in.Authorization, TokenPresent: len(in.DeviceToken) > 0}
		if change.TokenPresent {
			token, ok := decodeDeviceToken(w, in.DeviceToken)
			if !ok {
				return
			}
			change.Token = token
		}
		settings, err := store.SetIOSNotificationSettings(r.Context(), id, change)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		view(w, settings)
	}))
	mux.HandleFunc("PUT "+path+"/presence", handle(func(w http.ResponseWriter, r *http.Request, id string) {
		var in struct {
			Foreground *bool `json:"foreground"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if in.Foreground == nil {
			writeError(w, http.StatusBadRequest, "foreground is required")
			return
		}
		if err := store.IOSNotificationPresence(r.Context(), id, *in.Foreground); err != nil {
			a.fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	targetHandler := handle(func(w http.ResponseWriter, r *http.Request, id string) {
		notificationID := r.PathValue("notification")
		if !alarmsdata.ValidID(notificationID) {
			writeError(w, http.StatusBadRequest, "invalid notification ID")
			return
		}
		target, err := store.IOSNotificationTarget(r.Context(), id, notificationID)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, target)
	})
	mux.HandleFunc("GET "+path+"/{notification}", targetHandler)
	mux.HandleFunc("GET /api/v1/ios/notifications/{notification}/target", targetHandler)
}

func decodeDeviceToken(w http.ResponseWriter, raw json.RawMessage) ([]byte, bool) {
	var token *string
	if json.Unmarshal(raw, &token) == nil {
		if token == nil {
			return nil, true
		}
		if len(*token) > 0 && len(*token) <= 2*notificationsdata.MaxTokenBytes {
			if decoded, err := hex.DecodeString(*token); err == nil {
				return decoded, true
			}
		}
	}
	writeError(w, http.StatusBadRequest, "invalid APNs device token")
	return nil, false
}
