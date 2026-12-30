package voice

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"slices"
	"sync"
	"time"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
)

type callHistory struct {
	at     time.Time
	seq    int64
	recent []chatdata.Message
	older  summaryWindow
}

type summaryWindow struct {
	through int64
	items   []json.RawMessage
}

func (s *Service) history(ctx context.Context, call contract.Session) (callHistory, error) {
	if err := s.Store.CheckVoiceSession(ctx, call.SessionID); err != nil {
		return callHistory{}, err
	}
	messages, err := s.Store.Messages(ctx, call.SessionID, 200)
	if err != nil {
		return callHistory{}, err
	}
	h := callHistory{at: time.Now().UTC()}
	cutoff := h.at.Add(-48 * time.Hour)
	size := 2 // JSON array brackets
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		h.seq = max(h.seq, m.Seq)
		if m.Deleted || m.Text == "" || m.Voice != nil && m.Voice.Status == "streaming" {
			continue
		}
		m.Text = clip(stickerdata.PlainText(m.Text, m.Cards), 8000)
		if len(h.recent) < 12 {
			h.recent = append(h.recent, m)
			continue
		}
		if m.CreatedAt.Before(cutoff) {
			continue
		}
		raw, err := json.Marshal(m)
		if err != nil {
			return callHistory{}, err
		}
		size += len(raw) + 1
		if size > 48000 {
			break
		}
		h.older.items = append(h.older.items, raw)
		h.older.through = max(h.older.through, m.Seq)
	}
	slices.Reverse(h.recent)
	slices.Reverse(h.older.items)
	return h, nil
}

type summaryKey struct {
	session string
	through int64
	digest  [32]byte
}

type cachedSummary struct {
	summaryKey
	count int
	text  string
	at    time.Time
}

type summaryFlight struct {
	done chan struct{}
	text string
	ok   bool
}

type summaryCache struct {
	mu      sync.Mutex
	entries map[string]cachedSummary
	pending map[summaryKey]*summaryFlight
}

func summaryDigest(prompt string, raw []byte) [32]byte {
	hash := sha256.New()
	hash.Write([]byte(prompt))
	hash.Write(raw)
	return [32]byte(hash.Sum(nil))
}

// Reuse a prefix only while every covered message and the summary prompt still
// match. A seq alone would miss deletions, late ASR, edits and a sliding window.
func (c *summaryCache) lookup(session string, window summaryWindow, prompt string) (cachedSummary, bool) {
	if len(window.items) == 0 {
		return cachedSummary{}, true
	}
	c.mu.Lock()
	entry, ok := c.entries[session]
	c.mu.Unlock()
	if !ok || entry.count > len(window.items) || entry.through > window.through {
		return cachedSummary{}, false
	}
	raw, _ := json.Marshal(window.items[:entry.count])
	if entry.digest != summaryDigest(prompt, raw) {
		return cachedSummary{}, false
	}
	return entry, entry.through == window.through && entry.count == len(window.items)
}

func (s *Service) refresh(ctx context.Context, call contract.Session, window summaryWindow, trigger string) (string, bool) {
	start := time.Now()
	raw, _ := json.Marshal(window.items)
	key := summaryKey{call.SessionID, window.through, summaryDigest(promptdata.Resolve(ctx, "voice/history-summary"), raw)}
	c := &s.summaries
	c.mu.Lock()
	if entry, ok := c.entries[key.session]; ok && entry.summaryKey == key {
		c.mu.Unlock()
		return entry.text, true
	}
	if job := c.pending[key]; job != nil {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return "", false
		case <-job.done:
			return job.text, job.ok
		}
	}
	if c.pending == nil {
		c.pending = make(map[summaryKey]*summaryFlight)
		c.entries = make(map[string]cachedSummary)
	}
	job := &summaryFlight{done: make(chan struct{})}
	c.pending[key] = job
	c.mu.Unlock()

	text, err := s.Summarize(ctx, string(raw))
	job.ok = err == nil && ctx.Err() == nil
	if job.ok {
		job.text = clip(text, 8000)
	}
	c.mu.Lock()
	delete(c.pending, key)
	if job.ok && !c.entries[key.session].at.After(start) {
		const limit = 64
		if _, exists := c.entries[key.session]; !exists && len(c.entries) >= limit {
			var oldest cachedSummary
			for _, entry := range c.entries {
				if oldest.at.IsZero() || entry.at.Before(oldest.at) {
					oldest = entry
				}
			}
			delete(c.entries, oldest.session)
		}
		c.entries[key.session] = cachedSummary{key, len(window.items), job.text, start}
	}
	close(job.done)
	c.mu.Unlock()
	slog.Info("voice summary", "call_id", call.CallID, "trigger", trigger, "through_seq", key.through,
		"duration_ms", elapsedMS(start), "ok", job.ok)
	return job.text, job.ok
}

// WarmSummary runs after the transcript has settled, at most once per active
// call. Ordinary chat turns never trigger a voice summary.
func (s *Service) WarmSummary(ctx context.Context, call contract.Session, after int64) {
	if s.Summarize == nil {
		return
	}
	h, err := s.history(ctx, call)
	if err != nil || h.seq <= after || len(h.older.items) == 0 {
		return
	}
	if s.Prompts != nil {
		ctx, err = s.Prompts.CaptureIfAbsent(ctx)
		if err != nil {
			return
		}
	}
	s.refresh(ctx, call, h.older, "hangup")
}
