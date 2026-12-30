// Package api exposes conversation-scoped reads and state updates.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"unicode/utf8"

	data "github.com/dearsprout/sprout/internal/features/widgets/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type Store interface {
	Widget(context.Context, string, string) (data.Widget, error)
	WidgetState(context.Context, string, string) (data.State, error)
	UpdateWidgetState(context.Context, string, string, data.State) (data.State, error)
}

type Service struct{ Store Store }

func (s Service) Get(ctx context.Context, session, id string) (data.Widget, error) {
	if !data.ValidID(id) {
		return data.Widget{}, record.ErrInvalid
	}
	return s.Store.Widget(ctx, session, id)
}

func (s Service) State(ctx context.Context, session, id string) (data.State, error) {
	if !data.ValidID(id) {
		return data.State{}, record.ErrInvalid
	}
	return s.Store.WidgetState(ctx, session, id)
}

func (s Service) Update(ctx context.Context, session, id string, next data.State) (data.State, error) {
	v := bytes.TrimSpace(next.Value)
	if !data.ValidID(id) || next.Version < 0 || len(v) == 0 || len(v) > data.MaxState || v[0] != '{' || !utf8.Valid(v) || !json.Valid(v) {
		return data.State{}, record.ErrInvalid
	}
	next.Value = v
	return s.Store.UpdateWidgetState(ctx, session, id, next)
}
