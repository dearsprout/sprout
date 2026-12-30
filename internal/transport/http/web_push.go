package http

import (
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"

	"context"
	"net/http"
	"regexp"
)

type webPushStore interface {
	WebPushEnabled(context.Context, string) (bool, error)
	SetWebPushSubscription(context.Context, string, notificationsdata.WebSubscription) error
	DeleteWebPushSubscription(context.Context, string) error
	WebPushTarget(context.Context, string, string) (notificationsdata.Target, error)
}

var webSubscriptionID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)
var webNotificationID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (a *deviceRoutes) registerWebPush(mux *http.ServeMux, publicKey string) {
	const base = "/api/v1/web/notifications"
	store, ok := a.webPushStore, a.webPushStore != nil
	available := ok && publicKey != ""
	mux.HandleFunc("GET "+base, func(w http.ResponseWriter, r *http.Request) {
		var out struct {
			Available      bool   `json:"available"`
			Reason         string `json:"reason,omitempty"`
			VAPIDPublicKey string `json:"vapidPublicKey"`
			Enabled        bool   `json:"enabled"`
		}
		out.Available = available
		id := r.URL.Query().Get("subscriptionId")
		if id != "" && !webSubscriptionID.MatchString(id) {
			writeError(w, http.StatusBadRequest, "invalid subscription ID")
			return
		}
		if available {
			out.VAPIDPublicKey = publicKey
			if id != "" {
				var err error
				out.Enabled, err = store.WebPushEnabled(r.Context(), id)
				if err != nil {
					a.fail(w, r, err)
					return
				}
			}
		} else {
			out.Reason = "not_configured"
		}
		writeJSON(w, http.StatusOK, out)
	})
	const subscription = base + "/subscriptions/{id}"
	handle := func(fn func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			if !webSubscriptionID.MatchString(id) {
				writeError(w, http.StatusBadRequest, "invalid subscription ID")
				return
			}
			if !ok {
				writeError(w, http.StatusServiceUnavailable, "Web Push unavailable")
				return
			}
			fn(w, r, id)
		}
	}
	mux.HandleFunc("PUT "+subscription, handle(func(w http.ResponseWriter, r *http.Request, id string) {
		if !available {
			writeError(w, http.StatusServiceUnavailable, "Web Push unavailable")
			return
		}
		var in struct {
			Endpoint string `json:"endpoint"`
			Keys     struct {
				P256dh string `json:"p256dh"`
				Auth   string `json:"auth"`
			} `json:"keys"`
			Enabled *bool `json:"enabled"`
		}
		if !readStrictJSON(w, r, &in) {
			return
		}
		if in.Enabled == nil {
			writeError(w, http.StatusBadRequest, "enabled is required")
			return
		}
		s := notificationsdata.WebSubscription{Enabled: *in.Enabled}
		s.Endpoint, s.Keys.P256dh, s.Keys.Auth = in.Endpoint, in.Keys.P256dh, in.Keys.Auth
		if err := store.SetWebPushSubscription(r.Context(), id, s); err != nil {
			a.fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("DELETE "+subscription, handle(func(w http.ResponseWriter, r *http.Request, id string) {
		if err := store.DeleteWebPushSubscription(r.Context(), id); err != nil {
			a.fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("GET "+subscription+"/{notification}", handle(func(w http.ResponseWriter, r *http.Request, id string) {
		notification := r.PathValue("notification")
		if !webNotificationID.MatchString(notification) {
			writeError(w, http.StatusBadRequest, "invalid notification ID")
			return
		}
		target, err := store.WebPushTarget(r.Context(), id, notification)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, target)
	}))
}
