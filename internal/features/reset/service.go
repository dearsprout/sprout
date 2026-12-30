// Package reset owns the destructive assistant-reset use case. It deliberately
// has no model/tool entry point: reset is an explicit user HTTP action.
package reset

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	contract "github.com/dearsprout/sprout/internal/features/reset/contract"
)

var ErrBusy = errors.New("reset already in progress")

type Controller interface {
	Snapshot() (contract.State, <-chan struct{})
	Reset(context.Context) (contract.Cursor, error)
}

type Service struct {
	journal contract.Journal
	runtime contract.Runtime
	eraser  contract.Eraser
	op      sync.Mutex
	mu      sync.Mutex
	state   contract.State
	changed chan struct{}
}

func New(ctx context.Context, journal contract.Journal, runtime contract.Runtime, eraser contract.Eraser) (*Service, error) {
	s, err := journal.Read(ctx)
	if err != nil {
		return nil, err
	}
	return &Service{journal: journal, runtime: runtime, eraser: eraser, state: s, changed: make(chan struct{})}, nil
}

func (s *Service) Snapshot() (contract.State, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state, s.changed
}

func (s *Service) publish(st contract.State) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = st
	close(s.changed)
	s.changed = make(chan struct{})
}

// Recover runs before opening admission at daemon startup. Repeating erasure
// is safe and keeps the epoch originally allocated to the interrupted reset.
func (s *Service) Recover(ctx context.Context) error {
	s.op.Lock()
	defer s.op.Unlock()
	st, _ := s.Snapshot()
	if !st.Pending {
		return nil
	}
	if err := s.eraser.Erase(ctx); err != nil {
		return err
	}
	st.Pending = false
	if err := s.journal.Write(ctx, st); err != nil {
		return err
	}
	s.publish(st)
	return nil
}

func (s *Service) Reset(ctx context.Context) (contract.Cursor, error) {
	if !s.op.TryLock() {
		return contract.Cursor{}, ErrBusy
	}
	defer s.op.Unlock()
	if err := ctx.Err(); err != nil {
		return contract.Cursor{}, err
	}
	st, _ := s.Snapshot()
	if !st.Pending {
		if st.Epoch == math.MaxUint64 {
			return contract.Cursor{}, errors.New("reset epoch exhausted")
		}
		st.Epoch++
		st.AtMS = time.Now().UnixMilli()
		st.Pending = true
		if err := s.journal.Write(ctx, st); err != nil {
			return contract.Cursor{}, err
		}
		s.publish(st)
	}
	// Once intent is durable, a caller disconnect does not abandon the wipe.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if err := s.runtime.Quiesce(ctx); err != nil {
		return contract.Cursor{}, fmt.Errorf("quiesce reset: %w", err)
	}
	if err := s.eraser.Erase(ctx); err != nil {
		return contract.Cursor{}, fmt.Errorf("erase reset: %w", err)
	}
	// No public requests can enter until Resume succeeds. Keep pending durable
	// until a completely new runtime has opened its stores and caches.
	if err := s.runtime.Resume(ctx); err != nil {
		return contract.Cursor{}, fmt.Errorf("resume reset: %w", err)
	}
	st.Pending = false
	if err := s.journal.Write(ctx, st); err != nil {
		_ = s.runtime.Quiesce(ctx)
		return contract.Cursor{}, err
	}
	s.publish(st)
	return st.Cursor, nil
}
