package realtime

import (
	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/shared/quota"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/websocket"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
)

func clientCloseStatus(call contract.Call) websocket.StatusCode {
	switch call.Reason {
	case "service_stopping", "duration_limit", "client_unresponsive":
		return websocket.StatusGoingAway
	case "invalid_client_frame":
		return websocket.StatusPolicyViolation
	}
	if call.Status == contract.Failed {
		return websocket.StatusInternalError
	}
	return websocket.StatusNormalClosure
}

func keepalive(ctx context.Context, socket *websocket.Conn, interval, timeout time.Duration, failure mediaOutcome) mediaOutcome {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return mediaOutcome{}
		case <-ticker.C:
			if ctx.Err() != nil {
				return mediaOutcome{}
			}
			pingCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
			err := socket.Ping(pingCtx)
			cancel()
			if err != nil && ctx.Err() == nil {
				return failure
			}
		}
	}
}

type activeMedia struct {
	writes     *sync.Mutex
	connection *websocket.Conn
	idle       *mediaIdle
	omni       bool
	turns      *turnControl
}

func (a activeMedia) send(ctx context.Context, frame clientFrame) error {
	a.writes.Lock()
	defer a.writes.Unlock()
	return writeFrame(ctx, a.connection, frame)
}

type clientMessage struct {
	kind websocket.MessageType
	raw  []byte
}

// Keep one reader on the websocket. The client writer can then resume on an
// ASR result or deadline even when the microphone has gone completely quiet.
func readClient(ctx, wireCtx context.Context, frames *clientFrames, input chan<- clientMessage) mediaOutcome {
	for ctx.Err() == nil {
		kind, raw, err := frames.connection.Read(wireCtx)
		if err != nil {
			if ctx.Err() != nil {
				return mediaOutcome{}
			}
			return mediaOutcome{contract.Ended, "client_disconnected"}
		}
		select {
		case input <- clientMessage{kind, raw}:
		case <-ctx.Done():
			return mediaOutcome{}
		}
	}
	return mediaOutcome{}
}

func forwardClient(ctx, wireCtx context.Context, frames *clientFrames, ready <-chan activeMedia, observer *transcriptObserver, input <-chan clientMessage) mediaOutcome {
	var upstream activeMedia
	var resampler omniResampler
	invalid := 0
	hinted := false
	send := func(batch []clientFrame) mediaOutcome {
		for _, frame := range batch {
			upstream.idle.observe(frame.Type, "", frame.audible)
			if err := observer.client(ctx, frame); err != nil {
				return mediaOutcome{contract.Failed, "transcript_unavailable"}
			}
			if upstream.omni {
				switch frame.Type {
				case "conversation.item.truncate":
					if err := frames.send(wireCtx, mediaError{Type: "error", Code: "unsupported_operation", EventID: frame.EventID}); err != nil {
						return mediaOutcome{contract.Ended, "client_disconnected"}
					}
					continue
				case "response.cancel":
					if !upstream.idle.canCancel(frame.ResponseID) {
						continue
					}
					frame.ResponseID = ""
				}
				if !resampler.convert(&frame) {
					continue
				}
			}
			if err := upstream.send(ctx, frame); err != nil {
				if ctx.Err() != nil {
					return mediaOutcome{}
				}
				return mediaOutcome{contract.Failed, "provider_disconnected"}
			}
		}
		return mediaOutcome{}
	}
	for ctx.Err() == nil {
		var msg clientMessage
		var p *echoProbe
		var done <-chan struct{}
		var result <-chan recognition
		if t := upstream.turns; t != nil && t.jobs != nil {
			if p = t.pendingProbe(); p != nil {
				done, result = p.ctx.Done(), p.result
			}
		}
		var r recognition
		select {
		case <-ctx.Done():
			return mediaOutcome{}
		case msg = <-input:
			p = nil
		case <-done:
		case r = <-result:
		}
		if p != nil {
			batch, out := upstream.turns.finishProbe(ctx, p, r)
			if out.reason != "" {
				return out
			}
			if out = send(batch); out.reason != "" {
				return out
			}
			continue
		}
		frame, frameErr := decodeClientFrame(msg.raw)
		if upstream.connection == nil {
			select {
			case upstream = <-ready:
			default:
			}
		}
		if msg.kind == websocket.MessageText && frameErr == nil {
			invalid = 0
			if upstream.connection != nil && observer.opening != nil && (frame.audible || frame.Type == "response.cancel") {
				observer.opening.stopped.Store(true)
			}
			if observer.gate != nil && upstream.connection != nil {
				observer.gate.client(frame)
			}
			switch frame.Type {
			case "sprout.audio_stats":
				frame.logStats(observer.call.CallID)
				continue
			case "sprout.playback":
				if upstream.turns != nil {
					upstream.turns.playback(*frame.Playing)
				}
				continue
			}
			if upstream.connection != nil {
				batch := []clientFrame{frame}
				if upstream.turns != nil {
					switch frame.Type {
					case "input_audio_buffer.clear":
						upstream.turns.clearInput()
					case "response.create", "input_audio_buffer.commit":
						continue // VAD owns the commit and the response.
					case "input_audio_buffer.append":
						var result mediaOutcome
						batch, result = upstream.turns.microphone(ctx, frame)
						if result.reason != "" {
							return result
						}
					}
				}
				if outcome := send(batch); outcome.reason != "" {
					return outcome
				}
				continue
			}
			if !hinted {
				if err := frames.send(wireCtx, mediaError{Type: "error", Code: "call_not_active", EventID: frame.EventID}); err != nil {
					return mediaOutcome{contract.Ended, "client_disconnected"}
				}
				hinted = true
			}
			continue
		}
		if err := frames.send(wireCtx, mediaError{Type: "error", Code: "invalid_client_frame", EventID: frame.EventID}); err != nil {
			return mediaOutcome{contract.Ended, "client_disconnected"}
		}
		invalid++
		if invalid >= 3 {
			return mediaOutcome{contract.Failed, "invalid_client_frame"}
		}
	}
	return mediaOutcome{}
}

func (a *Media) forwardProvider(ctx, wireCtx context.Context, upstream *websocket.Conn, frames *clientFrames, idle *mediaIdle, observer *transcriptObserver, functions *toolMedia, turns *turnControl) mediaOutcome {
	for ctx.Err() == nil {
		kind, raw, err := upstream.Read(wireCtx)
		if ctx.Err() != nil {
			return mediaOutcome{}
		}
		if err != nil {
			return mediaOutcome{contract.Failed, "provider_disconnected"}
		}
		value, frameErr := decodeProviderEvent(raw)
		if kind != websocket.MessageText || frameErr != nil {
			return mediaOutcome{contract.Failed, "invalid_provider_frame"}
		}
		if value == nil {
			continue
		}
		if failure, rejected := value.(mediaError); rejected {
			if report := a.record.provider.Report; report != nil && quota.Failure(raw) {
				report(quota.ErrExhausted)
			}
			if observer.opening.reject(failure) {
				continue
			}
			observer.gate.provider(providerEvent{Type: "error"})
			idle.observe("response.done", "voice-tool-pending", false)
		}
		if update, ok := value.(detectionUpdate); ok {
			if !a.record.provider.verifyUpdate(a.mode, update) {
				return mediaOutcome{contract.Failed, "provider_unavailable"}
			}
			continue
		}
		if event, ok := value.(providerEvent); ok {
			observer.opening.observe(event)
			if report := a.record.provider.Report; report != nil && event.Type == "response.done" {
				var done struct {
					Response struct {
						Status  string
						Details json.RawMessage `json:"status_details"`
					}
				}
				if json.Unmarshal(raw, &done) == nil {
					if done.Response.Status == "completed" {
						report(nil)
					} else if quota.Failure(done.Response.Details) {
						report(quota.ErrExhausted)
					}
				}
			}
			if turns != nil {
				consumed, result := turns.observe(ctx, event)
				if result.reason != "" {
					return result
				}
				if consumed {
					continue
				}
			}
			if err := observer.provider(ctx, event); err != nil {
				slog.Warn("voice transcript projection failed", telemetry.FailureAt("voice.project", err))
				return mediaOutcome{contract.Failed, "transcript_unavailable"}
			}
			if event.Type == "conversation.item.input_audio_transcription.failed" || event.Type == "conversation.item.input_audio_transcription.delta" {
				continue // Internal release signal only. Keep the media wire unchanged.
			}
			if err := functions.observe(event, observer.userForResponse(event.ResponseID)); err != nil {
				return mediaOutcome{contract.Failed, "invalid_provider_tool"}
			}
			if event.Type == "response.function_call_arguments.done" {
				continue
			}
			switch event.Type {
			case "input_audio_buffer.speech_started", "input_audio_buffer.speech_stopped", "input_audio_buffer.cleared",
				"response.created", "response.done", "response.output_audio.delta":
				responseID := event.ResponseID
				if event.Response != nil {
					responseID = event.Response.ID
				}
				idle.observe(event.Type, responseID, event.audible)
			}
		}
		if err := frames.send(wireCtx, value); err != nil {
			return mediaOutcome{contract.Ended, "client_disconnected"}
		}
	}
	return mediaOutcome{}
}

func writeFrame(ctx context.Context, socket *websocket.Conn, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return socket.Write(ctx, websocket.MessageText, data)
}
