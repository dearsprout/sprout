package job

import (
	"context"
	"fmt"
)

// Router is assembled before workers start. Handlers own versioned product
// checkpoints; the router deliberately cannot inspect or rewrite that payload.
type Handler[W any] func(context.Context, W) error

type Router[W any] struct {
	handlers map[string]Handler[W]
	fallback Handler[W]
	kind     func(W) string
}

func NewRouter[W any](kind func(W) string, fallback Handler[W]) *Router[W] {
	return &Router[W]{handlers: make(map[string]Handler[W]), kind: kind, fallback: fallback}
}
func (r *Router[W]) Register(kind string, h Handler[W]) {
	if kind == "" || h == nil {
		panic("runtime: invalid handler")
	}
	if _, ok := r.handlers[kind]; ok {
		panic("runtime: duplicate handler " + kind)
	}
	r.handlers[kind] = h
}
func (r *Router[W]) Execute(ctx context.Context, w W) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if h := r.handlers[r.kind(w)]; h != nil {
		return h(ctx, w)
	}
	if r.fallback != nil {
		return r.fallback(ctx, w)
	}
	return fmt.Errorf("runtime: unregistered work kind %q", r.kind(w))
}
