package memory

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	memorydata "github.com/dearsprout/sprout/internal/features/memory/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	usercontextdata "github.com/dearsprout/sprout/internal/features/usercontext/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/quota"
	"github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type Observe func(context.Context, string, func(context.Context) observation.Task) (llm.Response, error)

func (observe Observe) Propose(ctx context.Context, input string) (string, error) {
	response, err := observe(ctx, "memory", func(snapshot context.Context) observation.Task {
		return observation.Task{
			Prompt: promptdata.Resolve(snapshot, "memory/maintain"),
			Input:  []agent.Item{agent.Text("user", input).WithQuoted(true)},
		}
	})
	if err != nil {
		return "", err
	}
	if len(response.Message.Calls()) != 0 {
		return "", errToolCall
	}
	return response.Message.Text(), nil
}

type Documents interface {
	Maintain(context.Context, string, time.Time, []memorydata.MemoryMessage, func(context.Context, string) (string, error)) (memorydata.MemoryResult, error)
}

type Store interface {
	UserTimeZone(context.Context) (usercontextdata.TimeZone, error)
	MemoryHeads(context.Context) ([]memorydata.MemoryHead, error)
	MemoryMessages(context.Context, memorydata.MemoryWindow) ([]memorydata.MemoryMessage, error)
	MemoryProgress(context.Context) (memorydata.MemoryProgress, error)
	SaveMemoryProgress(context.Context, memorydata.MemoryProgress) error
}

type memoryMonitor struct {
	store        Store
	docs         Documents
	propose      func(context.Context, string) (string, error)
	mu           sync.Mutex // Serializes progress and document commits, never inference.
	lastSchedule map[string]string
}

func Register(p *job.Periodic, store Store, docs Documents, observe Observe) {
	monitor := &memoryMonitor{store: store, docs: docs, propose: observe.Propose}
	for _, mode := range []string{memorydata.Review, memorydata.Nightly} {
		p.Register(job.Check{Name: "memory." + mode, Interval: memoryPoll, AfterCompletion: true, Run: func(ctx context.Context, now time.Time) error {
			if !quota.Available(ctx, "memory") {
				return nil
			}
			ctx, cancel := quota.Interruptible(ctx)
			defer cancel()
			err := monitor.tick(ctx, now, mode)
			if errors.Is(context.Cause(ctx), quota.ErrPaused) {
				return nil
			}
			return err
		}})
	}
}

func (m *memoryMonitor) initialize(ctx context.Context, now time.Time, heads []memorydata.MemoryHead) (memorydata.MemoryProgress, error) {
	p := memorydata.MemoryProgress{Day: now.AddDate(0, 0, -1).Format(time.DateOnly), Reviewed: map[string]int64{}}
	for _, h := range heads {
		p.Reviewed[h.Session] = h.Seq
		// On an upgrade only revisit the latest recent primary conversation.
		// Other old sessions are not queued for a full history replay.
		if !h.Primary || h.At.Before(now.Add(-24*time.Hour)) {
			continue
		}
		messages, err := m.store.MemoryMessages(ctx, memorydata.MemoryWindow{Session: h.Session, Latest: true})
		if err != nil {
			return p, err
		}
		last := h.At
		for _, msg := range slices.Backward(messages) {
			if msg.Seq > h.Seq {
				continue
			}
			if last.Sub(msg.At) > memoryQuiet {
				break
			}
			p.Reviewed[h.Session] = msg.Seq - 1
			last = msg.At
		}
	}
	return p, m.store.SaveMemoryProgress(ctx, p)
}

func (m *memoryMonitor) tick(ctx context.Context, now time.Time, mode string) (failure error) {
	started := time.Now()
	delay := memoryPoll
	defer func() {
		if failure != nil && ctx.Err() == nil {
			logMemoryDeferred(ctx, failure, delay)
		}
	}()
	zone, err := m.store.UserTimeZone(ctx)
	if err != nil {
		return &memoryFailure{"schedule", "read_timezone", err}
	}
	loc, err := time.LoadLocation(zone.TimeZone)
	if err != nil {
		return &memoryFailure{"schedule", "load_timezone", err}
	}
	now = now.In(loc)
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.store.MemoryProgress(ctx)
	if err != nil {
		return &memoryFailure{"schedule", "read_progress", err}
	}
	var heads []memorydata.MemoryHead
	if mode == memorydata.Review || p.Reviewed == nil {
		heads, err = m.store.MemoryHeads(ctx)
		if err != nil {
			return &memoryFailure{"schedule", "read_heads", err}
		}
	}
	if p.Reviewed == nil {
		p, err = m.initialize(ctx, now, heads)
		if err != nil {
			return &memoryFailure{"schedule", "initialize_progress", err}
		}
	}

	selection, err := decide(p, heads, mode, now)
	if err != nil {
		return &memoryFailure{"schedule", "parse_day", err}
	}
	due, day, head, q, retry := selection.Next, selection.day, selection.head, selection.window, selection.retry
	next := "on next conversation"
	if !due.IsZero() {
		next = due.In(loc).Format(time.RFC3339)
	}
	if m.lastSchedule == nil {
		m.lastSchedule = map[string]string{}
	}
	if m.lastSchedule[mode] != zone.TimeZone+" "+next {
		slog.InfoContext(ctx, "memory schedule", "zone", zone.TimeZone, "quiet", memoryQuiet, "mode", mode, "next", next)
		m.lastSchedule[mode] = zone.TimeZone + " " + next
	}
	if !selection.Admit {
		return nil
	}

	err = m.run(ctx, mode, day, q, head, &p)
	if err == nil || ctx.Err() != nil || errors.Is(err, errMemoryChanged) || errors.Is(err, errMemoryBusy) ||
		errors.Is(err, persona.ErrPersonaDocumentChanged) {
		return err
	}
	var f *memoryFailure
	if errors.As(err, &f) && (f.stage == "refresh_progress" || f.stage == "save_progress") {
		return err // Never persist stale or uncommitted cursors as a retry.
	}
	failedAt := now.Add(time.Since(started))
	retry = memoryRetryAfter(retry, head, failedAt)
	if mode == memorydata.Nightly {
		p.NightlyRetry = retry
	} else {
		if p.ReviewRetries == nil {
			p.ReviewRetries = map[string]memorydata.MemoryRetry{}
		}
		p.ReviewRetries[q.Session] = retry
	}
	if saveErr := m.store.SaveMemoryProgress(ctx, p); saveErr != nil {
		return errors.Join(err, &memoryFailure{mode, "save_progress", saveErr})
	}
	delay = retry.Next.Sub(failedAt)
	return err
}

var (
	errMemoryChanged = errors.New("transcript changed during memory observation")
	errMemoryBusy    = errors.New("conversation no longer idle at observed head")
	errToolCall      = fmt.Errorf("%w: unexpected tool call", memorydata.ErrMemoryProposal)
)

type memoryFailure struct {
	mode, stage string
	err         error
}

func (e *memoryFailure) Error() string { return e.mode + " " + e.stage + ": " + e.err.Error() }
func (e *memoryFailure) Unwrap() error { return e.err }

func logMemoryDeferred(ctx context.Context, err error, delay time.Duration) {
	if group, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range group.Unwrap() {
			logMemoryDeferred(ctx, e, delay)
		}
		return
	}
	mode, stage := "schedule", "load_state"
	if failure, ok := err.(*memoryFailure); ok {
		mode, stage, err = failure.mode, failure.stage, failure.err
	}
	reason := stage
	var httpErr *llm.HTTPError
	var protocol *llm.ProtocolError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		reason = "timeout"
	case errors.Is(err, context.Canceled):
		reason = "cancelled"
	case errors.Is(err, errToolCall):
		reason = "unexpected_tool_call"
	case errors.Is(err, memorydata.ErrMemoryProposal):
		reason = "invalid_proposal"
	case errors.Is(err, errMemoryChanged):
		reason = "transcript_changed"
	case errors.Is(err, errMemoryBusy):
		reason = "head_changed_or_busy"
	case errors.Is(err, persona.ErrPersonaDocumentChanged):
		reason = "document_version_changed"
	case errors.Is(err, agent.ErrReview):
		reason = "review_rejected"
	case errors.Is(err, agent.ErrBudget):
		reason = "budget_exhausted"
	case errors.Is(err, llm.ErrEmptyReply):
		reason = "empty_reply"
	case errors.As(err, &httpErr):
		reason = fmt.Sprintf("provider_http_%d", httpErr.StatusCode)
	case errors.As(err, &protocol):
		reason = "provider_protocol"
	case errors.Is(err, record.ErrInvalid):
		reason = "invalid_record"
	case errors.Is(err, record.ErrNotFound):
		reason = "missing_record"
	}
	telemetry.Logger(ctx).WarnContext(ctx, "memory maintenance deferred", "mode", mode, "stage", stage, "reason", reason,
		telemetry.Failure(err), "invalid_proposal", errors.Is(err, memorydata.ErrMemoryProposal), "retry", delay)
}

// Called with mu held. Only the model call can overlap the other worker.
func (m *memoryMonitor) observeUnlocked(ctx context.Context, input string) (string, error) {
	m.mu.Unlock()
	defer m.mu.Lock()
	return m.propose(ctx, input)
}

func (m *memoryMonitor) run(ctx context.Context, mode string, day time.Time, q memorydata.MemoryWindow, head int64, p *memorydata.MemoryProgress) (failure error) {
	stage := "read_messages"
	defer func() {
		if failure != nil {
			failure = &memoryFailure{mode, stage, failure}
		}
	}()
	batch, err := m.store.MemoryMessages(ctx, q)
	if err != nil {
		return err
	}
	if mode == memorydata.Review && (len(batch) == 0 || batch[len(batch)-1].Seq > head) {
		return errMemoryChanged
	}
	// Bound a single observation, retaining the unread suffix for the next tick.
	count, size := 0, 0
	for _, msg := range batch {
		if count > 0 && size+len(msg.Text) > 64<<10 {
			break
		}
		size += len(msg.Text)
		count++
	}
	messages := slices.Clone(batch[:count])
	for i := range messages {
		_, messages[i].DeleteOnly = p.DeleteOnly[messages[i].Seq]
	}
	var result memorydata.MemoryResult
	if count > 0 && (mode == memorydata.Nightly || slices.ContainsFunc(messages, func(m memorydata.MemoryMessage) bool { return m.Role == "user" })) {
		stage = "read_documents"
		result, err = m.docs.Maintain(ctx, mode, day, messages, func(ctx context.Context, input string) (string, error) {
			stage = "observe"
			raw, proposalErr := m.observeUnlocked(telemetry.With(llm.WithCategory(ctx, mode), "observation", mode, "input_bytes", len(input)), input)
			// The other worker may have committed progress, including erasures,
			// while this request was in flight. Refresh even on model failure.
			currentProgress, err := m.store.MemoryProgress(ctx)
			if err != nil {
				stage = "refresh_progress"
				return "", err
			}
			*p = currentProgress
			if proposalErr != nil {
				return "", proposalErr
			}
			stage = "recheck_messages"
			for _, msg := range messages {
				if _, erased := p.DeleteOnly[msg.Seq]; erased != msg.DeleteOnly {
					return "", errMemoryChanged
				}
			}
			current, err := m.store.MemoryMessages(ctx, q)
			if err != nil {
				return "", err
			}
			if !slices.Equal(batch, current) {
				return "", errMemoryChanged
			}
			if mode == memorydata.Review {
				stage = "recheck_head"
				heads, err := m.store.MemoryHeads(ctx)
				if err != nil {
					return "", err
				}
				if !slices.ContainsFunc(heads, func(h memorydata.MemoryHead) bool { return h.Session == q.Session && h.Seq == head && !h.Busy }) {
					return "", errMemoryBusy
				}
			}
			stage = "apply_proposal"
			return raw, nil
		})
		if err != nil {
			return err
		}
	}
	if mode == memorydata.Nightly {
		p.NightlyRetry = memorydata.MemoryRetry{}
		if count == len(batch) && count < 256 {
			p.Day = day.AddDate(0, 0, 1).Format(time.DateOnly)
			p.Through = 0
			maps.DeleteFunc(p.DeleteOnly, func(_ int64, date string) bool { return date < p.Day })
		} else {
			p.Through = messages[count-1].Seq
		}
	} else {
		for _, msg := range messages {
			date := msg.At.In(day.Location()).Format(time.DateOnly)
			if date >= p.Day && slices.Contains(result.DeleteOnly, msg.Seq) {
				if p.DeleteOnly == nil {
					p.DeleteOnly = map[int64]string{}
				}
				p.DeleteOnly[msg.Seq] = date
			}
		}
		p.Reviewed[q.Session] = messages[count-1].Seq
		delete(p.ReviewRetries, q.Session)
	}
	stage = "save_progress"
	if err := m.store.SaveMemoryProgress(ctx, *p); err != nil {
		return err
	}
	slog.InfoContext(ctx, "memory maintenance completed", "mode", mode, "day", day.Format(time.DateOnly), "messages", count, "facts", result.Facts, "changes", result.Changes, "rejected", result.Rejected)
	return nil
}
