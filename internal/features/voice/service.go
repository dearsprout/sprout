// Package voice owns call context and transcript policy. Media adapters own wire formats.
package voice

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type Store interface {
	CheckVoiceSession(context.Context, string) error
	Messages(context.Context, string, int) ([]chatdata.Message, error)
	BeginVoiceTranscript(context.Context, contract.Session, contract.Context) error
	ApplyVoiceTranscript(context.Context, contract.Session, contract.Event) error
	EndVoiceTranscript(context.Context, contract.Session) error
}
type Documents interface {
	ReadContextDocuments() (identitydata.PersonaMarkdown, error)
}
type TaskStore interface {
	SubmitVoiceTask(context.Context, contract.Session, string, string, string) (string, error)
	VoiceTaskResult(context.Context, contract.Session, string) (contract.TaskResult, error)
}

type Summarize func(context.Context, string) (string, error)
type Service struct {
	Store        Store
	Documents    Documents
	Prompts      promptdata.Source
	Summarize    Summarize
	TermGuidance func(context.Context) (string, <-chan struct{})
	summaries    summaryCache
}

type contextInput struct {
	Opening            *contract.Opening  `json:"incoming,omitempty"`
	CapturedAt         time.Time          `json:"capturedAt"`
	Identity           string             `json:"identity"`
	Soul               string             `json:"soul"`
	User               string             `json:"user"`
	Memory             string             `json:"memory"`
	Agents             string             `json:"agents"`
	EarlierSummary     string             `json:"earlierSummary,omitempty"`
	Recent             []chatdata.Message `json:"recent"`
	SummaryUnavailable bool               `json:"summaryUnavailable,omitempty"`
}

func (s *Service) Prepare(ctx context.Context, call contract.Session) (contract.Context, error) {
	start := time.Now()
	h, err := s.history(ctx, call)
	slog.Info("voice prepare messages", "call_id", call.CallID, "duration_ms", elapsedMS(start), "ok", err == nil)
	if err != nil {
		return contract.Context{}, err
	}
	start = time.Now()
	docs, err := s.Documents.ReadContextDocuments()
	slog.Info("voice prepare documents", "call_id", call.CallID, "duration_ms", elapsedMS(start), "ok", err == nil)
	if err != nil {
		return contract.Context{}, err
	}
	start = time.Now()
	if s.Prompts != nil {
		ctx, err = s.Prompts.CaptureIfAbsent(ctx)
		if err != nil {
			return contract.Context{}, err
		}
	}
	cached, current := s.summaries.lookup(call.SessionID, h.older, promptdata.Resolve(ctx, "voice/history-summary"))
	slog.Info("voice prepare summary", "call_id", call.CallID, "duration_ms", elapsedMS(start),
		"through_seq", cached.through, "target_seq", h.older.through, "current", current)
	in := contextInput{
		Opening:    call.Opening,
		CapturedAt: h.at, Identity: clip(docs.Identity, 8000), Soul: clip(docs.Soul, 8000),
		User: clip(docs.User, 8000), Memory: clip(docs.Memory, 8000), Agents: clip(docs.Agents, 8000),
		Recent: h.recent, EarlierSummary: cached.text, SummaryUnavailable: !current && s.Summarize == nil,
	}
	base := promptdata.Resolve(ctx, "voice/session")
	spoken := promptdata.Resolve(ctx, "voice/spoken-reply")
	// A late summary and a skin change may arrive in either order. Publish
	// the immutable history separately from the live, call-scoped guidance.
	var history atomic.Pointer[contextInput]
	history.Store(&in)
	render := func() (string, <-chan struct{}) {
		var terms string
		var changes <-chan struct{}
		if s.TermGuidance != nil {
			terms, changes = s.TermGuidance(ctx)
		}
		return history.Load().render(base, terms, spoken), changes
	}
	instructions, changes := render()
	var callTools []contract.Tool
	if _, ok := s.Store.(TaskStore); ok {
		callTools = []contract.Tool{{Name: "voice.delegate", Description: promptdata.Resolve(ctx, "tools/voice-delegate"), Parameters: map[string]any{"type": "object", "properties": map[string]any{"task": map[string]any{"type": "string"}}, "required": []string{"task"}, "additionalProperties": false}}}
	}
	snapshot := contract.Context{SpokenReply: spoken, Tools: callTools, Instructions: instructions, Revision: fmt.Sprintf("%x", sha256.Sum256([]byte(instructions))), ThroughSeq: h.seq, SummaryThroughSeq: cached.through, CapturedAt: h.at}
	if changes != nil {
		snapshot.Changes, snapshot.CurrentInstructions = changes, render
	}
	start = time.Now()
	err = s.Store.BeginVoiceTranscript(ctx, call, snapshot)
	slog.Info("voice prepare transcript", "call_id", call.CallID, "duration_ms", elapsedMS(start), "ok", err == nil)
	if err != nil {
		return contract.Context{}, err
	}
	if !current && s.Summarize != nil {
		// Keep the captured prompt generation, but bind inference to the live call,
		// not to the shorter setup deadline.
		snapshot.RefreshSummary = func(live context.Context) string {
			if live.Err() != nil {
				return instructions
			}
			work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
			defer cancel()
			stop := context.AfterFunc(live, cancel)
			defer stop()
			text, ok := s.refresh(work, call, h.older, "active")
			updated := in
			updated.EarlierSummary, updated.SummaryUnavailable = text, !ok
			history.Store(&updated)
			refreshed, _ := render()
			return refreshed
		}
	}
	return snapshot, nil
}

func (in contextInput) render(base, terms, spoken string) string {
	raw, _ := json.Marshal(in)
	if terms != "" {
		terms += "\n\n"
	}
	return base + "\n\n<call_context>\n" + string(raw) + "\n</call_context>\n\n" + terms + spoken
}

func elapsedMS(start time.Time) float64 { return float64(time.Since(start).Microseconds()) / 1000 }

func (s *Service) Observe(ctx context.Context, call contract.Session, event contract.Event) error {
	return s.Store.ApplyVoiceTranscript(ctx, call, event)
}
func (s *Service) End(ctx context.Context, call contract.Session) error {
	return s.Store.EndVoiceTranscript(ctx, call)
}
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// Execute persists a task before waiting. Hanging up stops the wait, not the task.
func (s *Service) Execute(ctx context.Context, call contract.Session, tool contract.ToolCall) (contract.TaskResult, error) {
	store, ok := s.Store.(TaskStore)
	if !ok || tool.Name != "voice.delegate" {
		return contract.TaskResult{}, recorderr.ErrInvalid
	}
	var args struct {
		Task string `json:"task"`
	}
	decoder := json.NewDecoder(strings.NewReader(tool.Arguments))
	decoder.DisallowUnknownFields()
	var trailing any
	if len(tool.Arguments) > 12000 || decoder.Decode(&args) != nil || decoder.Decode(&trailing) != io.EOF || strings.TrimSpace(args.Task) == "" || len(args.Task) > 8000 {
		return contract.TaskResult{}, recorderr.ErrInvalid
	}
	if tool.UserItemID == "" {
		return contract.TaskResult{}, recorderr.ErrInvalid
	}
	// ASR completion can arrive after the function request; bind only to its actual turn.
	var id string
	var err error
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		id, err = store.SubmitVoiceTask(waitCtx, call, tool.ID, tool.UserItemID, args.Task)
		if err == nil {
			break
		}
		if !errors.Is(err, recorderr.ErrNotFound) {
			return contract.TaskResult{}, err
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-waitCtx.Done():
			timer.Stop()
			return contract.TaskResult{}, waitCtx.Err()
		case <-timer.C:
		}
	}
	var pending *contract.PendingApproval
	var dismiss context.CancelFunc
	defer func() {
		if dismiss != nil {
			dismiss()
		}
	}()
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		result, err := store.VoiceTaskResult(ctx, call, id)
		if err != nil {
			return contract.TaskResult{}, err
		}
		if pending != nil && (result.Pending == nil || *pending != *result.Pending) {
			dismiss()
			pending = nil
		}
		if tool.Notify != nil && result.Pending != nil && pending == nil {
			pending = result.Pending
			dismiss = notifyApproval(ctx, tool, *pending)
		}
		switch result.Status {
		case "completed", "failed", "cancelled":
			result.PublishedToChat = strings.TrimSpace(result.Text) != ""
			text := spokenResult(result.Text)
			result.Text = clip(text, 24000)
			result.Truncated = len(result.Text) < len(text)
			result.Error = clip(result.Error, 1000)
			return result, nil
		}
		select {
		case <-ctx.Done():
			return contract.TaskResult{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

// Updates returns newly published chat context. Own-call transcriptions are already on the provider wire.
// ThroughSeq is a message ordering cursor, not an SSE event cursor.
func (s *Service) Updates(ctx context.Context, call contract.Session, after int64) ([]json.RawMessage, int64, error) {
	if err := s.Store.CheckVoiceSession(ctx, call.SessionID); err != nil {
		return nil, after, err
	}
	messages, err := s.Store.Messages(ctx, call.SessionID, 200)
	if err != nil {
		return nil, after, err
	}
	var out []json.RawMessage
	for _, m := range messages {
		if m.Seq <= after {
			continue
		}
		if m.Voice != nil && m.Voice.Status == "streaming" {
			break
		}
		after = max(after, m.Seq)
		if m.Deleted || m.Text == "" || m.Voice != nil && m.Voice.CallID == call.CallID {
			continue
		}
		m.Text = clip(stickerdata.PlainText(m.Text, m.Cards), 8000)
		raw, err := json.Marshal(m)
		if err != nil {
			return nil, after, err
		}
		out = append(out, raw)
	}
	if len(out) > 12 {
		out = out[len(out)-12:]
	}
	return out, after, nil
}

// Remove empty lines and identical adjacent lines from long replies. Every
// distinct fact stays, so this is not reported as truncation.
func spokenResult(text string) string {
	text = stickerdata.PlainText(text, nil)
	if len(text) < 1200 {
		return text
	}
	lines := strings.Split(text, "\n")
	out := lines[:0]
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" && (len(out) == 0 || out[len(out)-1] != line) {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}
