package http

import (
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"

	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

var (
	errASRDisconnect = errors.New("transcription client disconnected")
	errASRAudio      = errors.New("invalid transcription audio")
	errASRLimit      = errors.New("transcription audio limit")
)

func (a *audioRoutes) serveASR(w http.ResponseWriter, r *http.Request, asr Transcriber, store speechStore) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		writeError(w, http.StatusUpgradeRequired, "expected a WebSocket upgrade")
		return
	}
	if !sameOrigin(r) {
		writeError(w, http.StatusForbidden, "WebSocket origin not authorized")
		return
	}
	client, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{contract.ASRProtocol}, InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer client.CloseNow()
	if client.Subprotocol() != contract.ASRProtocol {
		_ = client.Close(websocket.StatusProtocolError, "transcription subprotocol required")
		return
	}
	client.SetReadLimit(contract.MaxASRChunk)
	deadline, stop := context.WithTimeout(r.Context(), 50*time.Second)
	defer stop()
	ctx, cancel := context.WithCancelCause(deadline)
	defer cancel(nil)
	upstream, err := asr.Open(ctx, false)
	if err != nil {
		asrFailure(r.Context(), client, "provider_unavailable", websocket.StatusInternalError)
		return
	}
	defer upstream.Close()
	if err := writeASREvent(ctx, client, contract.ASREvent{Type: "ready"}); err != nil {
		return
	}

	var finished atomic.Bool
	inputDone := make(chan struct{})
	go func() {
		defer close(inputDone)
		cancel(feedASR(ctx, r.Context(), client, upstream, &finished))
	}()
	defer func() {
		cancel(nil)
		_ = client.CloseNow()
		<-inputDone
	}()

	for {
		event, err := upstream.Read(ctx)
		if err != nil {
			switch cause := context.Cause(ctx); {
			case errors.Is(cause, errASRDisconnect), r.Context().Err() != nil:
				return
			case errors.Is(cause, errASRAudio):
				asrFailure(r.Context(), client, "invalid_audio", websocket.StatusPolicyViolation)
			case errors.Is(cause, errASRLimit):
				asrFailure(r.Context(), client, "audio_limit", websocket.StatusPolicyViolation)
			case errors.Is(cause, context.DeadlineExceeded):
				asrFailure(r.Context(), client, "transcription_timeout", websocket.StatusGoingAway)
			default:
				asrFailure(r.Context(), client, "provider_failed", websocket.StatusInternalError)
			}
			return
		}
		if event.Type == "final" {
			if !finished.Load() {
				asrFailure(r.Context(), client, "provider_failed", websocket.StatusInternalError)
				return
			}
			if err := store.CheckVoiceSession(ctx, r.PathValue("id")); err != nil {
				asrFailure(r.Context(), client, "session_unavailable", websocket.StatusPolicyViolation)
				return
			}
			if writeASREvent(ctx, client, event) == nil {
				_ = client.Close(websocket.StatusNormalClosure, "transcription complete")
			}
			return
		}
		if err := writeASREvent(ctx, client, event); err != nil {
			return
		}
	}
}

func feedASR(ctx, readCtx context.Context, client *websocket.Conn, upstream contract.ASRStream, finished *atomic.Bool) error {
	total := 0
	for {
		kind, raw, err := client.Read(readCtx)
		if err != nil {
			return errASRDisconnect
		}
		if kind == websocket.MessageText {
			var control struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(raw, &control) != nil || control.Type != "finish" {
				return errASRAudio
			}
			if finished.Swap(true) {
				continue
			}
			if err := upstream.Finish(ctx); err != nil {
				return err
			}
			continue
		}
		if finished.Load() || len(raw) == 0 || len(raw)%2 != 0 {
			return errASRAudio
		}
		total += len(raw)
		if total > contract.MaxInput {
			return errASRLimit
		}
		if err := upstream.Append(ctx, raw); err != nil {
			return err
		}
	}
}

func writeASREvent(ctx context.Context, client *websocket.Conn, event any) error {
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	write, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	return client.Write(write, websocket.MessageText, raw)
}

func asrFailure(ctx context.Context, client *websocket.Conn, code string, status websocket.StatusCode) {
	_ = writeASREvent(ctx, client, map[string]string{"type": "error", "code": code, "error": errorText(code)})
	_ = client.Close(status, code)
}
