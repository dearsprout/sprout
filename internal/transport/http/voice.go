package http

import (
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"

	"context"
	"encoding/base64"
	"errors"
	"github.com/coder/websocket"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

type voiceSessionChecker interface {
	CheckVoiceSession(context.Context, string) error
}

func (a *audioRoutes) registerVoice(mux *http.ServeMux, manager VoiceCalls) {
	check, ok := a.store.(voiceSessionChecker)
	if !ok {
		manager = nil
	}
	mux.HandleFunc("GET /api/v1/voice/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusOK, contract.Capabilities{Reason: "provider_unavailable", Protocol: contract.Protocol, Transport: "websocket", Encoding: "pcm_s16le", SampleRate: 24000, Channels: 1, MaxInputBytes: 9600})
			return
		}
		writeJSON(w, http.StatusOK, manager.Capabilities())
	})
	if a.incoming != nil {
		a.registerIncoming(mux)
	}
	const calls = "/api/v1/sessions/{id}/voice/calls"
	mux.HandleFunc("POST "+calls, func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		session := r.PathValue("id")
		var input contract.StartRequest
		if !validID(w, session) || !readJSON(w, r, &input) {
			return
		}
		if !a.checkVoiceCallSession(w, r, manager, check, session) {
			return
		}
		installation, ok := a.messageInstallation(w, r)
		if !ok {
			return
		}
		input.InstallationID = installation
		dial := manager.Start
		if a.incoming != nil {
			dial = a.incoming.Dial
		}
		result, created, err := dial(r.Context(), session, input)
		if err != nil {
			a.voiceFail(w, r, err)
			return
		}
		status := http.StatusOK
		if created {
			status = http.StatusCreated
		}
		writeJSON(w, status, result)
		slog.Info("voice admit", "call_id", result.Call.ID, "created", created, "duration_ms", float64(time.Since(start).Microseconds())/1000)
	})
	mux.HandleFunc("GET "+calls+"/{call}", func(w http.ResponseWriter, r *http.Request) {
		session, id := r.PathValue("id"), r.PathValue("call")
		if !validID(w, session) || !validID(w, id) {
			return
		}
		if manager == nil {
			a.voiceFail(w, r, contract.ErrUnavailable)
			return
		}
		call, err := manager.Get(session, id)
		if err != nil {
			a.voiceFail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, call)
	})
	mux.HandleFunc("POST "+calls+"/{call}/end", func(w http.ResponseWriter, r *http.Request) {
		session, id := r.PathValue("id"), r.PathValue("call")
		if !validID(w, session) || !validID(w, id) {
			return
		}
		if manager == nil {
			a.voiceFail(w, r, contract.ErrUnavailable)
			return
		}
		call, err := manager.End(session, id)
		if errors.Is(err, contract.ErrNotFound) {
			if !a.checkVoiceCallSession(w, r, manager, check, session) {
				return
			}
			call, err = manager.EndBeforeStart(session, id)
		}
		if err != nil {
			a.voiceFail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, call)
	})
	mux.HandleFunc("GET "+calls+"/{call}/stream", func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		session, id := r.PathValue("id"), r.PathValue("call")
		if !validID(w, session) || !validID(w, id) {
			return
		}
		if r.Method != http.MethodGet || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			writeError(w, http.StatusUpgradeRequired, "expected a WebSocket upgrade")
			return
		}
		if len(r.Header.Values("Sec-WebSocket-Version")) > 1 {
			w.Header().Set("Sec-WebSocket-Version", "13")
			writeError(w, http.StatusBadRequest, "multiple WebSocket versions")
			return
		}
		if !sameOrigin(r) {
			writeError(w, http.StatusForbidden, "WebSocket origin not authorized")
			return
		}
		token := voiceMediaToken(r)
		if token == "" {
			a.voiceFail(w, r, contract.ErrUnauthorized)
			return
		}
		if !a.checkVoiceCallSession(w, r, manager, check, session) {
			return
		}
		upgrade, err := manager.ReserveMedia(session, id, token)
		if err != nil {
			a.voiceFail(w, r, err)
			return
		}
		defer upgrade.Release()
		// Accept verifies the complete handshake, including Origin, and performs
		// the upgrade. Only an accepted socket consumes the reserved token.
		mediaContext := context.WithoutCancel(r.Context())
		connection, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{contract.Protocol}})
		if err != nil {
			return
		}
		if connection.Subprotocol() != contract.Protocol {
			_ = connection.Close(websocket.StatusPolicyViolation, "invalid_subprotocol")
			return
		}
		media, err := upgrade.Commit(mediaContext)
		if err != nil {
			_ = connection.Close(websocket.StatusPolicyViolation, "call_unavailable")
			return
		}
		slog.Info("voice media websocket", "call_id", id, "duration_ms", float64(time.Since(start).Microseconds())/1000)
		media.Serve(connection)
	})
}

func (a *audioRoutes) checkVoiceCallSession(w http.ResponseWriter, r *http.Request, manager VoiceCalls, check voiceSessionChecker, session string) bool {
	if manager == nil || !manager.Capabilities().Available {
		a.voiceFail(w, r, contract.ErrUnavailable)
		return false
	}
	if err := check.CheckVoiceSession(r.Context(), session); err != nil {
		a.fail(w, r, err)
		return false
	}
	return true
}

func voiceMediaToken(r *http.Request) string {
	var token string
	var protocol bool
	for _, header := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, item := range strings.Split(header, ",") {
			value := strings.TrimSpace(item)
			if strings.EqualFold(value, contract.Protocol) {
				if protocol || value != contract.Protocol {
					return ""
				}
				protocol = true
			}
			if strings.HasPrefix(value, contract.TokenProtocolPrefix) {
				if token != "" {
					return ""
				}
				token = strings.TrimPrefix(value, contract.TokenProtocolPrefix)
				decoded, err := base64.RawURLEncoding.Strict().DecodeString(token)
				if len(token) != 43 || err != nil || len(decoded) != 32 {
					return ""
				}
			}
		}
	}
	if !protocol {
		return ""
	}
	return token
}

func (a *audioRoutes) voiceFail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, contract.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, contract.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, contract.ErrUnauthorized):
		writeError(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, contract.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, contract.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, contract.ErrCapacity):
		writeError(w, http.StatusTooManyRequests, err.Error())
	default:
		a.fail(w, r, err)
	}
}

func (a *audioRoutes) registerIncoming(mux *http.ServeMux) {
	const path = "/api/v1/voice/incoming/{incoming}"
	check := func(w http.ResponseWriter, r *http.Request) (string, bool) {
		w.Header().Set("Cache-Control", "private, no-store")
		if !validID(w, r.PathValue("incoming")) {
			return "", false
		}
		return a.messageInstallation(w, r)
	}
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		if _, ok := check(w, r); !ok {
			return
		}
		result, err := a.incoming.Lookup(r.Context(), strings.ToLower(r.PathValue("incoming")))
		if err != nil {
			a.voiceFail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("POST "+path+"/answer", func(w http.ResponseWriter, r *http.Request) {
		installation, ok := check(w, r)
		if !ok {
			return
		}
		result, err := a.incoming.Answer(r.Context(), strings.ToLower(r.PathValue("incoming")), installation)
		if err != nil {
			a.voiceFail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("POST "+path+"/decline", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := check(w, r); !ok {
			return
		}
		result, err := a.incoming.Decline(r.Context(), strings.ToLower(r.PathValue("incoming")))
		if err != nil {
			a.voiceFail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
}
