package realtime

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/websocket"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

const (
	writeTimeout = 5 * time.Second
	pingInterval = 15 * time.Second
	pongTimeout  = 5 * time.Second
	closeGrace   = 3 * time.Second
)

// Media owns the single accepted media stream for its call.
type Media struct {
	manager *Manager
	record  *callRecord
	ctx     context.Context
	mode    contract.Mode
}

type callStateFrame struct {
	Type string        `json:"type"`
	Call contract.Call `json:"call"`
}

type mediaOutcome struct {
	status contract.Status
	reason string
}

type clientFrames struct {
	mu         sync.Mutex
	connection *websocket.Conn
	finished   bool
}

func (f *clientFrames) send(ctx context.Context, value any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.finished {
		return context.Canceled
	}
	// Keep the provider protocol private, including error payloads.
	switch v := value.(type) {
	case providerEvent:
		value = mediaEvent{
			Type: v.Type, EventID: v.EventID, ResponseID: v.ResponseID, ItemID: v.ItemID,
			OutputIndex: v.OutputIndex, ContentIndex: v.ContentIndex, AudioStartMS: v.AudioStartMS, AudioEndMS: v.AudioEndMS,
			Delta: v.Delta, Transcript: v.Transcript, Response: v.Response,
		}
	case mediaError:
		switch v.Code {
		case "provider_event_rejected":
			v.Error = "语音服务拒绝了该操作。"
		case "unsupported_operation":
			v.Error = "当前通话不支持此操作。"
		case "invalid_client_frame":
			v.Error = "通话消息格式无效。"
		case "call_not_active":
			v.Error = "通话尚未接通或已结束。"
		case "context_unavailable":
			v.Error = "无法加载通话上下文。"
		default:
			v.Error = "语音服务暂不可用。"
		}
		value = v
	}
	return writeFrame(ctx, f.connection, value)
}

func (f *clientFrames) finish(ctx context.Context, call contract.Call) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finished = true
	_ = writeFrame(ctx, f.connection, callStateFrame{"call.state", call})
}

func (a *Media) snapshot() contract.Call {
	a.manager.mu.Lock()
	defer a.manager.mu.Unlock()
	return a.record.call
}

// Active requires a live media stream. Hangup and transport cancellation
// take effect before websocket draining or transcript finalization.
func (m *Manager) Active(session, call string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.calls[callKey{session, call}]
	return r != nil && r.call.Status == contract.Active && r.media != nil && r.media.Err() == nil
}

func (a *Media) activate(ctx context.Context, voice string) (contract.Call, bool) {
	a.manager.mu.Lock()
	defer a.manager.mu.Unlock()
	if a.record.call.Status != contract.Connecting || a.ctx.Err() != nil {
		return contract.Call{}, false
	}
	a.record.media = ctx
	a.record.call.Status = contract.Active
	if a.record.provider.SupportsVoice(voice) {
		a.record.call.Voice = voice
	}
	a.record.call.Revision++
	a.record.call.UpdatedAt = time.Now().UTC()
	return a.record.call, true
}

func (a *Media) finish(result mediaOutcome) contract.Call {
	a.manager.mu.Lock()
	defer a.manager.mu.Unlock()
	switch {
	case errors.Is(a.ctx.Err(), context.DeadlineExceeded):
		result = mediaOutcome{contract.Ended, "duration_limit"}
	case a.manager.daemon.Err() != nil:
		result = mediaOutcome{contract.Ended, "service_stopping"}
	case result.reason == "":
		result = mediaOutcome{contract.Ended, "client_disconnected"}
	}
	a.manager.terminalLocked(a.record, result.status, result.reason, time.Now().UTC())
	return a.record.call
}

func (a *Media) Serve(client *websocket.Conn) {
	a.serve(client, mediaIdleTimeout, mediaBusyHold)
}

func (a *Media) serve(client *websocket.Conn, idleTimeout, busyHold time.Duration) {
	defer a.manager.releaseMedia()
	client.SetReadLimit(ClientFrameLimit)
	ctx, cancel := context.WithCancel(a.ctx)
	// A canceled coder/websocket read or write closes the socket. Keep the
	// established wire alive long enough to send the close handshake.
	wireCtx, stopWire := context.WithCancel(context.WithoutCancel(a.ctx))
	frames := &clientFrames{connection: client}
	var workers sync.WaitGroup
	results := make(chan mediaOutcome, 1)
	start := func(work func() mediaOutcome) {
		workers.Go(func() {
			if result := work(); result.reason != "" {
				select {
				case results <- result:
				default:
				}
			}
			cancel()
		})
	}
	var upstream *websocket.Conn
	var outcome mediaOutcome
	initial := a.snapshot()
	callRef := contract.Session{Opening: a.record.opening, SessionID: initial.SessionID, CallID: initial.ID, InstallationID: a.record.installationID}
	var snapshot contract.Context
	activated := false
	observer := newTranscriptObserver(a.manager.bridge, callRef, a.record.provider.transcriptWait)
	if callRef.Opening != nil {
		observer.opening = &openingTurn{rejected: make(chan struct{}, 1)}
	}
	observer.vad = a.mode == contract.ModeVAD
	confirmer, _ := a.manager.bridge.(voiceResponder)
	observer.gate = &confirmation{call: callRef, responder: confirmer}
	prepared := false
	defer func() {
		cancel()
		select {
		case outcome = <-results:
		default:
		}
		call := a.finish(outcome)
		// Release blocked media reads if either peer stalls during teardown.
		force := time.AfterFunc(closeGrace, stopWire)
		defer force.Stop()
		var closing sync.WaitGroup
		if upstream != nil {
			closing.Go(func() { _ = upstream.Close(websocket.StatusNormalClosure, "") })
		}
		frames.finish(wireCtx, call)
		_ = client.Close(clientCloseStatus(call), call.Reason)
		closing.Wait()
		stopWire()
		workers.Wait()
		if prepared {
			cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer stop()
			if err := observer.bridge.End(cleanup, callRef); err != nil {
				slog.Error("voice transcript finalization failed", "call_id", callRef.CallID, telemetry.FailureAt("voice.finalize", err))
			} else if activated {
				a.manager.warmSummary(callRef, snapshot.ThroughSeq)
			}
		}
	}()

	if initial.Status != contract.Connecting || ctx.Err() != nil {
		return
	}
	if err := frames.send(wireCtx, callStateFrame{"call.state", initial}); err != nil {
		outcome = mediaOutcome{contract.Ended, "client_disconnected"}
		return
	}
	ready := make(chan activeMedia, 1)
	input := make(chan clientMessage)
	start(func() mediaOutcome { return readClient(ctx, wireCtx, frames, input) })
	start(func() mediaOutcome { return forwardClient(ctx, wireCtx, frames, ready, observer, input) })
	start(func() mediaOutcome {
		return keepalive(ctx, client, pingInterval, pongTimeout, mediaOutcome{contract.Ended, "client_unresponsive"})
	})

	var actualVoice string
	var err error
	var writes sync.Mutex
	provider := a.record.provider
	var prepare func(context.Context) (contract.Context, error)
	if observer.bridge != nil {
		prepare = func(setup context.Context) (contract.Context, error) {
			got, err := observer.bridge.Prepare(setup, callRef)
			if err != nil {
				return contract.Context{}, err
			}
			prepared = true
			// Omni has no verified function contract. OpenAI needs explicit ASR
			// to bind a tool call to a real user message. Token Plan has native ASR.
			if provider.protocol == DashScopeOmni || provider.protocol != TokenPlanAudio && provider.inputTranscriptionModel == "" {
				got.Tools = nil
			}
			snapshot = got
			return got, nil
		}
	}
	upstream, actualVoice, err = provider.open(ctx, a.mode, a.record.preferredVoice, callRef.CallID, prepare)
	if err != nil {
		if ctx.Err() == nil {
			outcome = mediaOutcome{contract.Failed, "provider_unavailable"}
			if errors.Is(err, errPrepare) {
				outcome.reason = "context_unavailable"
			}
			_ = frames.send(wireCtx, mediaError{Type: "error", Code: outcome.reason})
		}
		return
	}
	activateStart := time.Now()
	active, ok := a.activate(ctx, actualVoice)
	if !ok {
		return
	}
	idle := newMediaIdle(time.Now(), a.mode, idleTimeout, busyHold)
	link := activeMedia{writes: &writes, connection: upstream, idle: idle, omni: provider.usesQwenAudioWire()}
	if a.mode == contract.ModeVAD {
		link.turns = &turnControl{
			provider: provider, observer: observer, sendUp: link.send,
			sendDown: func(_ context.Context, event any) error { return frames.send(wireCtx, event) },
			wake:     make(chan struct{}, 1), decided: make(map[string]bool),
		}
		if !link.omni {
			start(func() mediaOutcome { return link.turns.wait(ctx) })
		} else if provider.transcribe != nil {
			if provider.holdTranscriber != nil {
				release := provider.holdTranscriber()
				defer release()
			}
			link.turns.jobs = make(chan *echoProbe, 1)
			start(func() mediaOutcome { return link.turns.listen(ctx) })
		}
	}
	ready <- link
	if err := frames.send(wireCtx, callStateFrame{"call.state", active}); err != nil {
		outcome = mediaOutcome{contract.Ended, "client_disconnected"}
		return
	}
	activated = true
	if observer.opening != nil {
		workers.Go(func() {
			if result := observer.opening.run(ctx, link, frames, observer, provider); result.reason != "" {
				select {
				case results <- result:
				default:
				}
				cancel()
			}
		})
	}
	slog.Info("voice active", "call_id", callRef.CallID, "duration_ms", elapsedMS(activateStart),
		"admitted_to_media_ms", intervalMS(initial.CreatedAt, initial.UpdatedAt),
		"media_to_active_ms", elapsedMS(initial.UpdatedAt), "admitted_to_active_ms", elapsedMS(initial.CreatedAt))
	executor, _ := observer.bridge.(taskExecutor)
	if len(snapshot.Tools) == 0 {
		executor = nil
	}
	functions := &toolMedia{gate: observer.gate, spoken: snapshot.SpokenReply, protocol: provider.protocol, instructions: snapshot.Instructions, executor: executor, call: callRef, upstream: upstream, idle: idle, writeMu: &writes, queue: make(chan []contract.ToolCall, 8), pending: map[string][]contract.ToolCall{}, seen: map[string]bool{}}
	start(func() mediaOutcome { return functions.run(ctx) })
	if updater, ok := observer.bridge.(contextUpdater); ok {
		var summary chan string
		if snapshot.RefreshSummary != nil {
			summary = make(chan string, 1)
			workers.Go(func() { summary <- snapshot.RefreshSummary(ctx) })
		}
		start(func() mediaOutcome {
			return functions.updateCallContext(ctx, updater, snapshot, summary)
		})
	}
	if observer.bridge != nil {
		start(func() mediaOutcome { return observer.wait(ctx) })
	}
	start(func() mediaOutcome {
		return a.forwardProvider(ctx, wireCtx, upstream, frames, idle, observer, functions, link.turns)
	})
	start(func() mediaOutcome {
		return keepalive(ctx, upstream, pingInterval, pongTimeout, mediaOutcome{contract.Failed, "provider_unresponsive"})
	})
	start(func() mediaOutcome { return idle.wait(ctx) })
	<-ctx.Done()
}

type summaryWarmer interface {
	WarmSummary(context.Context, contract.Session, int64)
}

// Account for background work before the stream releases its own drain slot.
// A slow model never holds the media socket open or blocks a redial.
func (m *Manager) warmSummary(call contract.Session, after int64) {
	warmer, ok := m.bridge.(summaryWarmer)
	if !ok || m.daemon.Err() != nil {
		return
	}
	m.mu.Lock()
	if m.warming >= maxCalls {
		m.mu.Unlock()
		return
	}
	m.warming++
	m.mediaCount++
	m.mu.Unlock()
	go func() {
		defer m.releaseMedia()
		ctx, cancel := context.WithTimeout(m.daemon, 25*time.Second)
		defer cancel()
		warmer.WarmSummary(ctx, call, after)
		m.mu.Lock()
		m.warming--
		m.mu.Unlock()
	}()
}
