package realtime

import (
	"context"
	"strings"
	"sync"

	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
)

type voiceResponder interface {
	Answer(context.Context, contract.Session, contract.PendingApproval, contract.VoiceAnswer)
}

type notice struct {
	valid context.Context
	card  contract.PendingApproval
}

// One question at a time on a stream. The media layer correlates item IDs
// only. Meaning, interruptions and echoes are for the reviewer to assess.
type confirmation struct {
	mu             sync.Mutex
	call           contract.Session
	responder      voiceResponder
	current        *question
	awaitingNotice bool
	noticeResponse string
	seen           map[string]bool
}

type question struct {
	notice
	contract.VoiceAnswer
}

func (g *confirmation) busy(oral bool) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return oral && g.current != nil && g.current.valid.Err() == nil
}

func (g *confirmation) begin(n notice) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.awaitingNotice = true
	if n.card.Oral && g.responder != nil && n.card.CallID == g.call.CallID {
		g.current = &question{notice: n}
	}
}

func (g *confirmation) isNotice(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return id != "" && g.noticeResponse == id
}
func (g *confirmation) client(f clientFrame) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if q := g.current; q != nil && (f.Type == "response.cancel" || f.Type == "conversation.item.truncate") && (f.ResponseID == "" || q.ResponseID == f.ResponseID) {
		q.Interrupted = true
	}
}

func (g *confirmation) provider(e providerEvent) {
	g.mu.Lock()
	var answered *question
	defer func() {
		g.mu.Unlock()
		if answered != nil {
			g.responder.Answer(answered.valid, g.call, answered.card, answered.VoiceAnswer)
		}
	}()
	q := g.current
	if q != nil && q.valid.Err() != nil {
		q = nil
		g.current = nil
	}
	if e.Type == "response.created" && e.Response != nil && g.awaitingNotice {
		g.awaitingNotice = false
		g.noticeResponse = e.Response.ID
		if q != nil && q.ResponseID == "" {
			q.ResponseID = e.Response.ID
		}
	}
	if e.Type == "error" {
		g.awaitingNotice = false
		if q != nil {
			q.Interrupted = true
		}
	}
	if e.Type == "conversation.item.input_audio_transcription.completed" && e.ItemID != "" && strings.TrimSpace(e.Transcript) != "" {
		if g.seen == nil {
			g.seen = map[string]bool{}
		}
		if g.seen[e.ItemID] {
			return
		}
		g.seen[e.ItemID] = true
		if q != nil && q.ResponseID != "" && (q.ItemID == "" || q.ItemID == e.ItemID) {
			q.ItemID = e.ItemID
			answered, g.current = q, nil
		}
		return
	}
	if q == nil || q.ResponseID == "" {
		return
	}
	switch e.Type {
	case "input_audio_buffer.committed":
		if !g.seen[e.ItemID] && q.ItemID == "" {
			q.ItemID = e.ItemID
		}
	case "conversation.item.input_audio_transcription.failed", "conversation.item.input_audio_transcription.completed":
		if q.ItemID == e.ItemID {
			q.ItemID = ""
		}
	case "sprout.interrupt", "conversation.item.truncated":
		if e.ResponseID == "" || e.ResponseID == q.ResponseID {
			q.Interrupted = true
		}
	case "response.done":
		if e.Response != nil && e.Response.ID == q.ResponseID && e.Response.Status != "completed" {
			q.Interrupted = true
		}
	}
}
