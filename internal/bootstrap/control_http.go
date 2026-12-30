package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	localhttps "github.com/dearsprout/sprout/internal/bootstrap/https"
	"github.com/dearsprout/sprout/internal/bootstrap/update"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
)

func expectedStop(err error) bool {
	return err == nil || errors.Is(err, context.Canceled) || errors.Is(err, http.ErrServerClosed)
}

func controls(status control.Status, stop func(), https *localhttps.Server, maintenance ...*update.Control) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		current := status
		if https != nil {
			current.HTTPSURL = https.HTTPSStatus().URL
		}
		_ = json.NewEncoder(w).Encode(current)
	})
	if len(maintenance) > 0 {
		mux.HandleFunc("POST /update/idle", maintenance[0].Reserve)
	}
	if https != nil {
		for _, op := range []string{"status", "enable", "disable", "reset"} {
			method := http.MethodPost
			if op == "status" {
				method = http.MethodGet
			}
			mux.HandleFunc(method+" /https/"+op, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(https.Command(r.Context(), op))
			})
		}
	}
	mux.HandleFunc("POST /stop", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		stop()
	})
	return mux
}
