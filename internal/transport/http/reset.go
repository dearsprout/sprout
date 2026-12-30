package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	productreset "github.com/dearsprout/sprout/internal/features/reset"
	setup "github.com/dearsprout/sprout/internal/features/setup/contract"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type resetCursor struct {
	Epoch uint64 `json:"resetEpoch"`
	AtMS  int64  `json:"resetAtMs"`
}

type HTTPSProvider interface {
	HTTPSStatus() setup.HTTPSStatus
	CertificateDER() []byte
}

// ResetHandler lives outside the replaceable user runtime. The initiating HTTP
// request and reset subscriptions therefore survive cancellation of that runtime.
func ResetHandler(s productreset.Controller, next http.Handler, log *slog.Logger, https HTTPSProvider) http.Handler {
	if log == nil {
		log = slog.Default()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/server/https", func(w http.ResponseWriter, r *http.Request) {
		var status setup.HTTPSStatus
		if https != nil {
			status = https.HTTPSStatus()
		}
		writeJSON(w, http.StatusOK, status)
	})
	mux.HandleFunc("GET "+setup.CertificatePath, func(w http.ResponseWriter, r *http.Request) {
		var der []byte
		if https != nil {
			der = https.CertificateDER()
		}
		if len(der) == 0 {
			writeError(w, 404, "not_found")
			return
		}
		w.Header().Set("Content-Type", "application/x-x509-ca-cert")
		w.Header().Set("Content-Disposition", `attachment; filename="sprout-ca.cer"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(der)))
		_, _ = w.Write(der)
	})
	reset := func(w http.ResponseWriter, r *http.Request) {
		// The original operation has no parameters. Accept an empty body or {};
		// reject unknown intent rather than silently applying a wider reset.
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
		if err != nil {
			writeError(w, 400, "invalid_params")
			return
		}
		if len(b) > 0 {
			var object map[string]json.RawMessage
			if json.Unmarshal(b, &object) != nil || object == nil || len(object) != 0 {
				writeError(w, 400, "invalid_params")
				return
			}
		}
		cursor, err := s.Reset(r.Context())
		if err != nil {
			if errors.Is(err, productreset.ErrBusy) {
				writeError(w, 409, "reset_in_progress")
			} else {
				log.Error("assistant reset failed; instance remains unavailable pending recovery", telemetry.FailureAt("assistant.reset", err))
				writeError(w, 503, "reset_failed")
			}
			return
		}
		writeJSON(w, 200, struct {
			OK    bool   `json:"ok"`
			Epoch uint64 `json:"resetEpoch"`
			AtMS  int64  `json:"resetAtMs"`
		}{true, cursor.Epoch, cursor.AtMS})
	}
	mux.HandleFunc("POST /api/v1/server/reset", reset)
	mux.HandleFunc("GET /api/v1/server/reset/events", func(w http.ResponseWriter, r *http.Request) {
		last := r.URL.Query().Get("afterSeq")
		if h := r.Header.Get("Last-Event-ID"); h != "" {
			last = h
		}
		var epoch uint64
		if last != "" {
			var err error
			epoch, err = strconv.ParseUint(last, 10, 64)
			if err != nil {
				writeError(w, 400, "invalid_params")
				return
			}
		}
		st, _ := s.Snapshot()
		if epoch > st.Epoch {
			writeError(w, 400, "invalid_reset_epoch")
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeError(w, 500, "stream_unavailable")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, ": reset subscription\n\n")
		flusher.Flush()
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			st, changed := s.Snapshot()
			if !st.Pending && st.Epoch > epoch {
				payload, _ := json.Marshal(resetCursor{st.Epoch, st.AtMS})
				if _, err := fmt.Fprintf(w, "id: %d\nevent: reset.required\ndata: %s\n\n", st.Epoch, payload); err != nil {
					return
				}
				flusher.Flush()
				epoch = st.Epoch
			}
			select {
			case <-r.Context().Done():
				return
			case <-changed:
			case <-ticker.C:
				if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	})
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st, _ := s.Snapshot()
		if st.Pending {
			w.Header().Set("Retry-After", "2")
			writeError(w, 503, "reset_in_progress")
			return
		}
		next.ServeHTTP(w, r)
	}))
	return mux
}
