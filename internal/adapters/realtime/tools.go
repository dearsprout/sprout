package realtime

import (
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"

	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
)

type taskExecutor interface {
	Execute(context.Context, contract.Session, contract.ToolCall) (contract.TaskResult, error)
}
type contextUpdater interface {
	Updates(context.Context, contract.Session, int64) ([]json.RawMessage, int64, error)
}

// toolMedia owns one bounded function-result lane. Provider reads and microphone audio never wait for work.
type toolMedia struct {
	gate             *confirmation
	spoken, protocol string
	instructions     string // protected by writeMu, shared with history refresh
	executor         taskExecutor
	call             contract.Session
	upstream         *websocket.Conn
	idle             *mediaIdle
	writeMu          *sync.Mutex
	queue            chan []contract.ToolCall
	pending          map[string][]contract.ToolCall // provider-reader-owned
	seen             map[string]bool                // provider-reader-owned
}

func (t *toolMedia) observe(e providerEvent, source string) error {
	if e.Type == "response.function_call_arguments.done" {
		if t.seen[e.CallID] {
			return nil
		}
		if t.executor == nil || e.Name != "voice__delegate" || len(t.seen) >= 128 || e.ResponseID == "" {
			return errFrame
		}
		t.seen[e.CallID] = true
		if t.gate != nil && t.gate.isNotice(e.ResponseID) {
			return nil
		}
		batch := t.pending[e.ResponseID]
		if len(batch) >= 8 {
			return errFrame
		}
		t.pending[e.ResponseID] = append(batch, contract.ToolCall{ID: e.CallID, Name: "voice.delegate", Arguments: e.Arguments, UserItemID: source})
	}
	if e.Type == "response.done" && e.Response != nil {
		batch := t.pending[e.Response.ID]
		delete(t.pending, e.Response.ID)
		if len(batch) > 0 && e.Response.Status == "completed" {
			select {
			case t.queue <- batch:
			default:
				return errFrame
			}
		}
	}
	return nil
}

type delivery struct {
	notice
	outputs []map[string]any
}

// Execute each handoff once. Waits may overlap, but a single writer delivers
// a question or a batch of final outputs only between spoken turns.
func (t *toolMedia) run(parent context.Context) mediaOutcome {
	ctx, cancel := context.WithCancel(parent)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()
	ready := make(chan delivery)
	var pending []delivery
	active := 0
	var retry <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return mediaOutcome{}
		case batch := <-t.queue:
			active++
			t.idle.observe("tool.started", "", false)
			workers.Go(func() { t.execute(ctx, batch, ready) })
		case out := <-ready:
			pending = append(pending, out)
		case <-retry:
			retry = nil
		}
		for len(pending) > 0 {
			out := pending[0]
			if out.valid != nil && out.valid.Err() != nil {
				pending = pending[1:]
				continue
			}
			t.idle.mu.Lock()
			quiet := !t.idle.inputPending && !t.idle.callerActive && t.idle.responseID == ""
			t.idle.mu.Unlock()
			// An outstanding question serializes only other questions. An unrelated
			// result or a screen notice may still be delivered between turns.
			if quiet && t.gate != nil && t.gate.busy(out.card.Oral) {
				if i := slices.IndexFunc(pending, func(d delivery) bool { return !t.gate.busy(d.card.Oral) }); i > 0 {
					pending[0], pending[i] = pending[i], pending[0]
					continue
				}
			}
			if !quiet || t.gate != nil && t.gate.busy(out.card.Oral) {
				if retry == nil {
					retry = time.After(80 * time.Millisecond)
				}
				break
			}
			if err := t.deliver(ctx, out); err != nil {
				return mediaOutcome{contract.Failed, "provider_disconnected"}
			}
			if out.outputs != nil {
				active--
				if active == 0 {
					t.idle.observe("tool.done", "", false)
				}
			}
			pending = pending[1:]
		}
	}
}

func (t *toolMedia) execute(ctx context.Context, batch []contract.ToolCall, ready chan<- delivery) {
	outputs := make([]map[string]any, len(batch))
	var group sync.WaitGroup
	for i, call := range batch {
		group.Go(func() {
			call.Notify = func(valid context.Context, card contract.PendingApproval) {
				select {
				case ready <- delivery{notice: notice{valid, card}}:
				case <-valid.Done():
				case <-ctx.Done():
				}
			}
			result, err := t.executor.Execute(ctx, t.call, call)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				slog.Warn("voice task failed", "call_id", t.call.CallID, "tool_call_id", call.ID, telemetry.FailureAt("voice.task", err))
				code := "task_unavailable"
				if errors.Is(err, recorderr.ErrInvalid) {
					code = "invalid_task_arguments"
				}
				result = contract.TaskResult{Status: "failed", Error: code}
			}
			result.SpokenReply = t.spoken
			raw, _ := json.Marshal(result)
			outputs[i] = map[string]any{"type": "conversation.item.create", "item": map[string]any{"type": "function_call_output", "call_id": call.ID, "output": string(raw)}}
		})
	}
	group.Wait()
	select {
	case ready <- delivery{outputs: outputs}:
	case <-ctx.Done():
	}
}

func (t *toolMedia) deliver(ctx context.Context, out delivery) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if out.valid != nil {
		if out.valid.Err() != nil {
			return nil
		}
		raw, _ := json.Marshal(out.card.Question)
		instructions := t.appendContext(t.instructions, "approval_question", raw)
		if err := t.update(ctx, instructions); err != nil {
			return err
		}
		t.gate.begin(out.notice)
	}
	for _, frame := range out.outputs {
		if err := writeFrame(ctx, t.upstream, frame); err != nil {
			return err
		}
	}
	t.idle.observe("response.created", "voice-tool-pending", false)
	if err := writeFrame(ctx, t.upstream, map[string]string{"type": "response.create"}); err != nil {
		return err
	}
	if out.valid != nil {
		// Restore exactly the current context. Neither protocol receives
		// response.create instructions or a second function output.
		return t.update(ctx, t.instructions)
	}
	return nil
}

func (t *toolMedia) appendContext(base, tag string, raw []byte) string {
	suffix := ""
	if t.spoken != "" {
		suffix = "\n\n" + t.spoken
	}
	return strings.TrimSuffix(base, suffix) + "\n\n<" + tag + ">\n" + string(raw) + "\n</" + tag + ">" + suffix
}

func (t *toolMedia) update(ctx context.Context, instructions string) error {
	session := map[string]any{"instructions": instructions}
	if t.protocol == "" || t.protocol == "openai-realtime" {
		session["type"] = "realtime"
	}
	return writeFrame(ctx, t.upstream, map[string]any{"type": "session.update", "session": session})
}

func (t *toolMedia) updateCallContext(ctx context.Context, updater contextUpdater, initial contract.Context, summary <-chan string) mediaOutcome {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	after := initial.ThroughSeq
	base := initial.Instructions
	changes := initial.Changes
	var retained []json.RawMessage
	for {
		updated := base
		chatChanged := false
		select {
		case <-ctx.Done():
			return mediaOutcome{}
		case <-changes:
		case updated = <-summary:
			summary = nil
		case <-ticker.C:
			messages, next, err := updater.Updates(ctx, t.call, after)
			if err != nil {
				if ctx.Err() != nil {
					return mediaOutcome{}
				}
				return mediaOutcome{contract.Failed, "context_unavailable"}
			}
			after = next
			if len(messages) == 0 {
				continue
			}
			retained = append(retained, messages...)
			if len(retained) > 12 {
				retained = retained[len(retained)-12:]
			}
			chatChanged = true
		}
		if ctx.Err() != nil {
			return mediaOutcome{}
		}
		if initial.CurrentInstructions != nil {
			updated, changes = initial.CurrentInstructions()
		}
		if !chatChanged && updated == base {
			continue
		}
		base = updated
		instructions := base
		if len(retained) > 0 {
			raw, _ := json.Marshal(retained)
			instructions = t.appendContext(base, "published_chat", raw)
		}
		t.writeMu.Lock()
		t.instructions = instructions
		err := t.update(ctx, instructions)
		t.writeMu.Unlock()
		if err != nil {
			return mediaOutcome{contract.Failed, "provider_disconnected"}
		}
	}
}
