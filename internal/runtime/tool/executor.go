package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

const DefaultResultLimit = 256 << 10

type Registry struct {
	// ResolveUndeclared identifies a tool for error messages only. It cannot authorize or rewrite a call.
	ResolveUndeclared func(context.Context, Call) (name, namespace string)
	Recover           func(context.Context, Call) (Result, bool, error)
	mu                sync.RWMutex
	defs              map[string]Definition
	loaders           map[string]NamespaceLoader
}
type NamespaceLoader interface {
	Load(context.Context, Scope) ([]Definition, error)
}

func NewRegistry() *Registry {
	return &Registry{defs: map[string]Definition{}, loaders: map[string]NamespaceLoader{}}
}
func (r *Registry) RegisterNamespace(name string, l NamespaceLoader) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if name == "" || l == nil || r.loaders[name] != nil {
		return errors.New("invalid namespace")
	}
	r.loaders[name] = l
	return nil
}
func (r *Registry) LoadNamespace(ctx context.Context, s Scope, name string) error {
	r.mu.RLock()
	l := r.loaders[name]
	r.mu.RUnlock()
	if l == nil {
		return errors.New("unknown namespace")
	}
	ds, err := l.Load(ctx, s)
	if err != nil {
		return err
	}
	for _, d := range ds {
		if !strings.HasPrefix(d.Name, name+".") || d.Visible == nil {
			return errors.New("invalid namespace binding")
		}
	}
	return r.RegisterAll(ds)
}
func (r *Registry) Register(d Definition) error { return r.RegisterAll([]Definition{d}) }
func (r *Registry) RegisterAll(ds []Definition) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := map[string]bool{}
	for _, d := range ds {
		if d.Handler == nil || d.Name == "" || d.Version == "" || seen[d.Name] || r.defs[d.Name].Handler != nil || !json.Valid(d.Parameters) {
			return errors.New("invalid tool declaration")
		}
		seen[d.Name] = true
	}
	for _, d := range ds {
		if d.External || d.Annotations == (Annotations{}) {
			d.Annotations = Annotations{Destructive: true, OpenWorld: true}
		}
		if d.Annotations.Destructive {
			d.Annotations.ReadOnly = false
		}
		if d.ArgumentLimit <= 0 {
			d.ArgumentLimit = 1 << 20
		}
		if d.Timeout <= 0 {
			d.Timeout = time.Minute
		}
		d.Parameters = slices.Clone(d.Parameters)
		r.defs[d.Name] = d
	}
	return nil
}
func (r *Registry) lookup(name string) Definition {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.defs[name]
}
func (d Definition) allowed(ctx context.Context, s Scope, names []string) bool {
	return d.Handler != nil && slices.ContainsFunc(names, func(pattern string) bool { return pattern == "*" || hook.Match(pattern, d.Name) }) && (d.Visible == nil || d.Visible(ctx, s))
}
func (r *Registry) Definitions(ctx context.Context, s Scope, names []string) []llm.Tool {
	defs, _ := r.definitions(ctx, s, names, false)
	return defs
}

// BaseDefinitions keeps the catalog stable for drivers that bind it once.
// Phase-dependent tools stay declared, but still require Callable at admission.
func (r *Registry) BaseDefinitions(ctx context.Context, s Scope, names []string) ([]llm.Tool, bool) {
	return r.definitions(ctx, s, names, true)
}

func (r *Registry) definitions(ctx context.Context, s Scope, names []string, base bool) ([]llm.Tool, bool) {
	r.mu.RLock()
	var ds []Definition
	for _, d := range r.defs {
		ds = append(ds, d)
	}
	r.mu.RUnlock()
	var out []llm.Tool
	var deferred bool
	for _, d := range ds {
		if !d.allowed(ctx, s, names) {
			continue
		}
		if base && d.DeferredNamespace != "" {
			deferred = true
			continue
		}
		if base || d.Advertise == nil || d.Advertise(ctx) {
			d.Parameters = slices.Clone(d.Parameters)
			out = append(out, d.Tool)
		}
	}
	slices.SortFunc(out, func(a, b llm.Tool) int { return strings.Compare(a.Name, b.Name) })
	return out, deferred
}

// Callable returns a loading hint only for an otherwise permitted declaration.
func (r *Registry) Callable(ctx context.Context, s Scope, names []string, name string) (bool, string) {
	d := r.lookup(name)
	if !d.allowed(ctx, s, names) {
		return false, ""
	}
	if d.Advertise != nil && !d.Advertise(ctx) {
		return false, d.DeferredNamespace
	}
	return true, ""
}

type ReceiptStore interface {
	Lookup(context.Context, Call) (Result, bool, error)
	Begin(context.Context, Action) error
	Finish(context.Context, Action, Result) error
}
type Executor struct {
	Registry *Registry
	store    ReceiptStore
}

func NewExecutor(r *Registry, store ReceiptStore) *Executor { return &Executor{r, store} }
func Authorize(ctx context.Context, a Action, chain []Authorizer) hook.Decision {
	for _, check := range chain {
		if check == nil {
			break
		}
		d, err := check(ctx, a)
		if err != nil || len(d.Rewrite) > 0 {
			break
		}
		switch d.Verdict {
		case hook.Next:
			continue
		case hook.Allow, hook.Deny:
			return d
		case hook.Wait:
			if d.Ref != "" {
				return d
			}
		}
		break
	}
	return hook.Decision{Verdict: hook.Deny}
}
func (e *Executor) Annotations(name string) Annotations { return e.Registry.lookup(name).Annotations }
func (e *Executor) Version(name string) string          { return e.Registry.lookup(name).Version }

var ErrUncertain = errors.New("tool outcome unknown")

func (e *Executor) Execute(ctx context.Context, c Call, chain Chain) (Result, error) {
	if result, found, err := e.Recover(ctx, c); found || err != nil {
		return result, err
	}
	return e.dispatch(ctx, e.Registry.lookup(c.Name), c, chain)
}

// Recover checks bound receipts and uncertain effects without authorizing
// or dispatching a call. An empty result alone is not proof of non-execution.
func (e *Executor) Recover(ctx context.Context, c Call) (Result, bool, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, false, err
	}
	uncertain := c.InFlight != nil && !c.InFlight.ReadOnly && !c.InFlight.Idempotent
	if e.store != nil {
		got, found, err := e.store.Lookup(ctx, c)
		if errors.Is(err, ErrUncertain) {
			uncertain = true
		} else if err != nil || found {
			return got, found, err
		}
	}
	if uncertain {
		d := e.Registry.lookup(c.Name)
		if d.Recover == nil && e.Registry != nil {
			d.Recover = e.Registry.Recover
		}
		if d.Recover != nil {
			if result, found, err := d.Recover(ctx, c); found || err != nil {
				return result, found, err
			}
		}
		return Result{}, false, ErrUncertain
	}
	return Result{}, false, nil
}

func (e *Executor) dispatch(ctx context.Context, d Definition, c Call, chain Chain) (Result, error) {
	fail := func(msg string) (Result, error) { return Result{Text: msg, IsError: true}, nil }
	const unavailable = "tool unavailable for this request; use an available declared tool instead"
	if c.NameInferred || c.Version == "" {
		if resolve := e.Registry.ResolveUndeclared; resolve != nil {
			name, namespace := resolve(ctx, c)
			target := e.Registry.lookup(name)
			if namespace != "" && target.allowed(ctx, c.Scope, chain.Allowed) {
				return Result{IsError: true, Retain: true, LoadedNamespace: namespace,
					Text: fmt.Sprintf("本次未声明该工具，未执行。%s 已加载，按参数重新调用。下次直接调用 %s，参数定义 %s", namespace, name, target.Parameters)}, nil
			}
		}
		return fail(unavailable)
	}
	if d.Version != c.Version || !d.allowed(ctx, c.Scope, chain.Allowed) {
		return fail(unavailable)
	}
	a := Action{Call: c, Annotations: d.Annotations, OriginalArguments: c.Arguments}
	bind := func(raw string) error {
		if _, err := DecodeArguments(raw, d.ArgumentLimit); err != nil {
			return err
		}
		if raw == "" {
			raw = "{}"
		}
		a.Arguments = raw
		var err error
		if d.Bind != nil {
			a.Target, a.Summary, err = d.Bind(json.RawMessage(raw))
		}
		return err
	}
	if bind(c.Arguments) != nil {
		return fail(ArgumentHint(d.Parameters, c.Arguments, "invalid arguments"))
	}
	ctx = progress.WithCall(ctx, c.ID)
	p := hook.Payload{Event: hook.PreToolUse, Tool: c.Name, RunID: c.RunID, CallID: c.ID, Step: c.Step, Arguments: json.RawMessage(a.Arguments)}
	pre, err := hook.Dispatch(ctx, chain.Hooks, p)
	if err != nil {
		return Result{}, err
	}
	if pre.Verdict == hook.Wait {
		return Result{WaitKind: "approval", Ref: pre.Ref}, nil
	}
	if pre.Verdict == hook.Deny && pre.Reason != "" {
		return fail(pre.Reason)
	}
	if pre.Verdict == hook.Deny {
		return fail("blocked before execution")
	}
	if len(pre.Rewrite) > 0 && bind(string(pre.Rewrite)) != nil {
		return fail(ArgumentHint(d.Parameters, string(pre.Rewrite), "invalid rewritten arguments"))
	}
	switch decision := Authorize(ctx, a, chain.Authorize); decision.Verdict {
	case hook.Allow:
	case hook.Wait:
		return Result{WaitKind: "approval", Ref: decision.Ref}, nil
	default:
		return fail("permission denied")
	}
	if !d.allowed(ctx, c.Scope, chain.Allowed) {
		return fail(unavailable)
	}
	if chain.Reserve != nil {
		if err = chain.Reserve(ctx, a); err != nil {
			return Result{}, err
		}
	}
	if e.store != nil {
		if err = e.store.Begin(ctx, a); err != nil {
			return Result{}, err
		}
	} else if chain.Reserve == nil && !a.Annotations.ReadOnly && !a.Annotations.Idempotent {
		return Result{}, errors.New("missing receipt store")
	}
	limited, cancel := context.WithTimeout(ctx, d.Timeout)
	defer cancel()
	step := progress.Begin(ctx, progress.Step{Kind: progress.Tool, Tool: d.Name})
	log := telemetry.Logger(ctx).With("call_id", progress.CallID(ctx), "tool", d.Name, "step", c.Step)
	log.InfoContext(ctx, "tool started")
	started := time.Now()
	result, err := d.Handler(limited, a)
	outcome := "success"
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		outcome = "timeout"
	case errors.Is(err, context.Canceled):
		outcome = "cancelled"
	case err != nil || result.IsError:
		outcome = "failed"
	case result.WaitKind != "":
		outcome = "waiting"
	}
	log.InfoContext(ctx, "tool finished", "duration_ms", time.Since(started).Milliseconds(), "result", outcome)
	step.End()
	if err != nil {
		return Result{}, err
	}
	limit := d.Limit
	if limit == 0 {
		limit = DefaultResultLimit
	}
	if len(result.Text) > limit {
		result.Text = strings.ToValidUTF8(result.Text[:limit], "")
	}
	if e.store != nil {
		if err = e.store.Finish(ctx, a, result); err != nil {
			return Result{}, err
		}
	}
	p.Event = hook.PostToolUse
	p.Text = result.Text
	p.Arguments = json.RawMessage(a.Arguments)
	if _, err = hook.Dispatch(ctx, chain.Hooks, p); err != nil {
		slog.WarnContext(ctx, "observation failed", "call", c.ID)
	}
	return result, nil
}

// BatchSize selects the next independent prefix. Writes require explicit
// opt-in, the same built-in and per-call durable receipts. Never mix with reads.
func (e *Executor) BatchSize(pending []llm.ToolCall) int {
	for i, c := range pending {
		d := e.Registry.lookup(c.Name)
		if d.External || !d.Annotations.ReadOnly {
			if i != 0 || d.External || d.BatchSize == nil || e.store == nil {
				return max(i, 1)
			}
			ids := map[string]bool{}
			n := 0
			for _, next := range pending {
				if next.Name != c.Name || ids[next.ID] {
					break
				}
				ids[next.ID] = true
				n++
			}
			return max(1, min(n, d.BatchSize(pending[:n])))
		}
	}
	return len(pending)
}
func (e *Executor) Batch(ctx context.Context, calls []Call, chain Chain) ([]Result, error) {
	out := make([]Result, len(calls))
	errs := make([]error, len(calls))
	var wg sync.WaitGroup
	if len(calls) > 1 {
		pending := make([]llm.ToolCall, len(calls))
		for i, c := range calls {
			pending[i] = c.ToolCall
		}
		if e.BatchSize(pending) != len(calls) {
			return nil, errors.New("unsafe batch")
		}
	}
	for i, c := range calls {
		wg.Go(func() { out[i], errs[i] = e.Execute(ctx, c, chain) })
	}
	wg.Wait()
	return out, errors.Join(errs...)
}

func (e *Executor) Scoped(reg *Registry, receipts ReceiptStore) *Executor {
	if reg == nil {
		reg = e.Registry
	}
	if receipts == nil {
		receipts = e.store
	}
	return NewExecutor(reg, receipts)
}
func (e *Executor) Discovery(name string) bool { return e.Registry.lookup(name).Discovery }
func (e *Executor) Versions() map[string]string {
	e.Registry.mu.RLock()
	defer e.Registry.mu.RUnlock()
	v := map[string]string{}
	for name, d := range e.Registry.defs {
		v[name] = d.Version
	}
	return v
}
