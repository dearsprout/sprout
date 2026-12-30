// Package contract defines the instance reset boundary shared by transport,
// product orchestration and persistence adapters.
package contract

import "context"

type Cursor struct {
	Epoch uint64 `json:"reset_epoch"`
	AtMS  int64  `json:"reset_at_ms"`
}

type State struct {
	Cursor
	Pending bool `json:"pending"`
}

// Journal survives removal of user data. Pending is an intent to finish the
// same reset after a process interruption, never an instruction to restore it.
type Journal interface {
	Read(context.Context) (State, error)
	Write(context.Context, State) error
}

// Runtime must stop admission and join every old request and worker before
// Quiesce succeeds. A timeout must fail closed, not permit data removal.
type Runtime interface {
	Quiesce(context.Context) error
	Resume(context.Context) error
}

type Eraser interface{ Erase(context.Context) error }
