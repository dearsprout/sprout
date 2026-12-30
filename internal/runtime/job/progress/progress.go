// Package progress observes host execution. It has no messages, arguments or
// results, and never participates in dispatch or recovery decisions.
package progress

import (
	"context"
	"crypto/rand"
	"github.com/dearsprout/sprout/internal/shared/redact"
	"slices"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

const (
	Queued       = "queued"
	Preparing    = "preparing"
	InputReview  = "input_review"
	WaitingModel = "waiting_model"
	Receiving    = "receiving"
	Thinking     = "thinking"
	Output       = "output"
	Arguments    = "tool_arguments"
	OutputReview = "output_review"
	Tool         = "tool"
	Approval     = "waiting_approval"
	Capacity     = "waiting_capacity"
	Retry        = "retrying"
	Children     = "waiting_subtasks"
	Input        = "waiting_input"
	Process      = "waiting_process"
	Recovering   = "recovering"
)

type Step struct {
	Kind     string    `json:"kind"`
	Tool     string    `json:"tool,omitempty"`
	Phase    string    `json:"phase,omitempty"`
	Started  time.Time `json:"started_at"`
	Last     time.Time `json:"last_activity_at"`
	Role     string    `json:"role,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	Number   int       `json:"model_call,omitempty"`
	Retry    int       `json:"retry,omitempty"`
	Thinking int       `json:"thinking_chars,omitempty"`
	Output   int       `json:"output_chars,omitempty"`
	LastData time.Time `json:"last_data_at,omitzero"`
	Resume   time.Time `json:"resume_at,omitzero"`
}

type Finished struct {
	Kind     string    `json:"kind"`
	Tool     string    `json:"tool,omitempty"`
	Phase    string    `json:"phase,omitempty"`
	Started  time.Time `json:"started_at,omitzero"`
	Duration int64     `json:"duration_ms"`
	Number   int       `json:"model_call,omitempty"`
	Retry    int       `json:"retry,omitempty"`
}

type Snapshot struct {
	Generation int64      `json:"generation"`
	Current    Step       `json:"current"`
	History    []Finished `json:"history,omitempty"`
	Calls      int        `json:"model_calls"`
	Tokens     int        `json:"tokens"`
}

// Move retains a bounded timeline. Lease heartbeats and observation ticks
// never move either activity timestamp.
func (s *Snapshot) Move(next Step, now time.Time) {
	old := s.Current
	if old.Kind != "" && !old.Started.IsZero() {
		s.History = append(s.History, Finished{old.Kind, old.Tool, old.Phase, old.Started, max(0, now.Sub(old.Started).Milliseconds()), old.Number, old.Retry})
		if len(s.History) > 32 {
			s.History = s.History[len(s.History)-32:]
		}
	}
	if next.Started.IsZero() {
		next.Started = now
	}
	if next.Last.IsZero() {
		next.Last = now
	}
	s.Current = next
}

type Tracker struct {
	mu     sync.Mutex
	write  sync.Mutex
	state  Snapshot
	active []*Scope
	save   func(Snapshot, bool)
}
type Scope struct {
	t    *Tracker
	step Step
}
type key struct{}
type reviewKey struct{}

func WithReview(ctx context.Context, scope *Scope) context.Context {
	return context.WithValue(ctx, reviewKey{}, scope)
}
func Review(ctx context.Context) *Scope {
	s, _ := ctx.Value(reviewKey{}).(*Scope)
	return s
}

type attemptKey struct{}
type Attempt struct {
	Role, ID  string
	Step, Try int
}

func WithAttempt(ctx context.Context, a Attempt) context.Context {
	return context.WithValue(ctx, attemptKey{}, a)
}
func Inference(ctx context.Context) Attempt {
	a, _ := ctx.Value(attemptKey{}).(Attempt)
	if a.ID == "" {
		a.ID = rand.Text()
	}
	a.Step = max(1, a.Step)
	a.Try = max(1, a.Try)
	return a
}

func New(initial Snapshot, save func(Snapshot, bool)) *Tracker {
	return &Tracker{state: initial, save: save}
}
func With(ctx context.Context, t *Tracker) context.Context { return context.WithValue(ctx, key{}, t) }
func From(ctx context.Context) *Tracker                    { t, _ := ctx.Value(key{}).(*Tracker); return t }

func (t *Tracker) Snapshot() Snapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.state
	s.History = slices.Clone(s.History)
	return s
}

// Never hold the state lock across a storage call. Serializing just the
// publications prevents a slow writer from overwriting a newer snapshot.
func (t *Tracker) publish(change bool) {
	if t.save == nil {
		return
	}
	t.write.Lock()
	defer t.write.Unlock()
	t.save(t.Snapshot(), change)
}

func Begin(ctx context.Context, step Step) *Scope {
	t := From(ctx)
	if t == nil {
		t = New(Snapshot{}, nil)
	}
	t.mu.Lock()
	step.Phase = t.state.Current.Phase
	if step.Kind == Retry {
		step.Number = t.state.Calls
	}
	t.state.Move(step, time.Now().UTC())
	s := &Scope{t, t.state.Current}
	t.active = append(t.active, s)
	t.mu.Unlock()
	t.publish(true)
	return s
}

func (s *Scope) foreground() bool {
	a := s.t.active
	return len(a) > 0 && a[len(a)-1] == s
}

// End restores a nested caller or another still-running parallel tool.
// In particular the last finished tool cannot remain current.
func (s *Scope) End() {
	t := s.t
	t.mu.Lock()
	visible := s.foreground()
	t.active = slices.DeleteFunc(t.active, func(x *Scope) bool { return x == s })
	if visible {
		next := Step{Kind: Preparing, Phase: t.state.Current.Phase}
		if n := len(t.active); n > 0 {
			next = t.active[n-1].step
			next.Started = time.Time{}
			next.Last = time.Time{}
		}
		t.state.Move(next, time.Now().UTC())
		if n := len(t.active); n > 0 {
			t.active[n-1].step = t.state.Current
		}
	}
	t.mu.Unlock()
	if visible {
		t.publish(true)
	}
}

func (s *Scope) update(fn func(*Step), data bool) Step {
	t := s.t
	t.mu.Lock()
	old := s.step
	fn(&s.step)
	now := time.Now().UTC()
	change := old.Kind != s.step.Kind || old.Tool != s.step.Tool
	if change {
		s.step.Started = now
	}
	if data {
		s.step.LastData = now
	}
	if change || data {
		s.step.Last = now
	}
	visible := s.foreground()
	if visible {
		if change {
			t.state.Move(s.step, now)
		} else {
			t.state.Current = s.step
		}
	}
	step := s.step
	t.mu.Unlock()
	if visible && change {
		t.publish(true)
	}
	return step
}

func (s *Scope) Attempt(n int) {
	s.update(func(v *Step) { v.Retry = n - 1 }, false)
}
func (s *Scope) Provider() Step {
	return s.update(func(v *Step) {
		s.t.state.Calls++
		v.Number = s.t.state.Calls
		v.Kind = WaitingModel
	}, false)
}
func (s *Scope) Data(kind, tool string, thinking, output int) Step {
	return s.update(func(v *Step) {
		if kind != "" {
			v.Kind, v.Tool = kind, tool
		} else if v.Kind == WaitingModel {
			v.Kind = Receiving
		}
		v.Thinking += thinking
		v.Output += output
	}, true)
}
func (s *Scope) ProviderDone(tokens int, success bool) Step {
	return s.update(func(v *Step) {
		s.t.state.Tokens += tokens
		if success {
			v.Kind, v.Tool = OutputReview, ""
		}
	}, false)
}
func (s *Scope) Tick() Step {
	s.t.mu.Lock()
	v := s.step
	s.t.mu.Unlock()
	if !v.LastData.IsZero() {
		s.t.publish(false)
	}
	return v
}

func Phase(ctx context.Context, phase string) {
	t := From(ctx)
	if t == nil {
		return
	}
	t.mu.Lock()
	v := t.state.Current
	if phase == v.Phase {
		t.mu.Unlock()
		return
	}
	v.Phase = phase
	v.Started = time.Time{}
	v.Last = time.Time{}
	t.state.Move(v, time.Now().UTC())
	for _, a := range t.active {
		a.step.Phase = phase
	}
	if n := len(t.active); n > 0 {
		t.active[n-1].step = t.state.Current
	}
	t.mu.Unlock()
	telemetry.Logger(ctx).InfoContext(ctx, "work phase changed", "phase", phase, "call_id", CallID(ctx))
	t.publish(true)
}

type callKey struct{}

func WithCall(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, callKey{}, redact.Log(id))
}
func CallID(ctx context.Context) string {
	id, _ := ctx.Value(callKey{}).(string)
	return id
}

// Acquire only reports a wait when immediate admission actually failed.
func Acquire(ctx context.Context, slots chan struct{}, reason string) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case slots <- struct{}{}:
		return true
	default:
	}
	until, _ := ctx.Deadline()
	log := telemetry.Logger(ctx)
	if id := CallID(ctx); id != "" {
		log = log.With("call_id", id)
	}
	log.InfoContext(ctx, "waiting for capacity", "reason", reason, "deadline", until)
	s := Begin(ctx, Step{Kind: Capacity})
	defer s.End()
	select {
	case slots <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}
