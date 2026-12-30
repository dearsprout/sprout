package quota

import (
	"context"
	"encoding/json"
	"errors"
)

var ErrExhausted = errors.New("quota exhausted")
var ErrPaused = errors.New("waiting for quota")

func IsExhausted(err error) bool {
	var q interface{ QuotaExhausted() bool }
	return errors.Is(err, ErrExhausted) || errors.As(err, &q) && q.QuotaExhausted()
}

// Only inspect provider error fields. A successful response may quote an error.
func Failure(raw []byte) bool {
	type failure struct{ Code, Type, Message string }
	var v struct {
		failure
		Error failure
	}
	_ = json.Unmarshal(raw, &v)
	for _, f := range []failure{v.failure, v.Error} {
		if Exhausted(f.Code) || Exhausted(f.Type) || Exhausted(f.Message) {
			return true
		}
	}
	return false
}

type backgroundKey struct{}
type background struct {
	available func(string) bool
	cancel    context.CancelCauseFunc
}

func Background(ctx context.Context, available func(string) bool) context.Context {
	return context.WithValue(ctx, backgroundKey{}, background{available: available})
}
func IsBackground(ctx context.Context) bool { return ctx.Value(backgroundKey{}) != nil }
func Available(ctx context.Context, ref string) bool {
	b, _ := ctx.Value(backgroundKey{}).(background)
	return b.available == nil || b.available(ref)
}

// Interruptible scopes a refusal to one unit of work. Its owner releases the
// lease, while cancelled persistence calls cannot settle a partial failure.
func Interruptible(ctx context.Context) (context.Context, context.CancelFunc) {
	b, _ := ctx.Value(backgroundKey{}).(background)
	ctx, b.cancel = context.WithCancelCause(ctx)
	return context.WithValue(ctx, backgroundKey{}, b), func() { b.cancel(nil) }
}

type Pause struct{ Provider string }

func (*Pause) Error() string { return ErrPaused.Error() }
func (*Pause) Unwrap() error { return ErrPaused }
func Suspend(ctx context.Context, provider string) error {
	b, _ := ctx.Value(backgroundKey{}).(background)
	err := &Pause{provider}
	if b.cancel != nil {
		b.cancel(err)
	}
	return err
}
