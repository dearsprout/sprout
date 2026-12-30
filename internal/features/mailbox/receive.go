package mailbox

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"time"

	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
)

func (s *Service) reload() {
	s.listener.Lock()
	defer s.listener.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	select {
	case s.changed <- struct{}{}:
	default:
	}
}
func (s *Service) Run(ctx context.Context) {
	s.op.Lock()
	if a, err := s.store.Account(ctx); err == nil {
		_ = s.driver.ForgetExcept(a.Key)
	}
	s.op.Unlock()
	var workers sync.WaitGroup
	workers.Add(1)
	go func() { defer workers.Done(); s.queue(ctx) }()
	defer workers.Wait()
	delay := time.Second
	for ctx.Err() == nil {
		s.listener.Lock()
		run, cancel := context.WithCancel(ctx)
		s.cancel = cancel
		select {
		case <-s.changed:
		default:
		}
		s.listener.Unlock()
		a, err := s.store.Account(run)
		if err == nil && (a.Key == "" || a.State == mb.PendingVerification || a.State == "paused" || a.ErrorCode == "auth_failed") {
			<-run.Done()
			cancel()
			delay = time.Second
			continue
		}
		started := time.Now()
		if err == nil {
			err = s.listen(run, &a)
			if run.Err() == nil {
				a.State, a.ErrorCode = "error", "network"
				if errors.Is(err, mb.ErrLogin) {
					a.ErrorCode = "auth_failed"
				}
				if e := s.store.SyncMailbox(run, a, nil); e == nil && a.ErrorCode == "auth_failed" {
					cancel()
					continue
				}
			}
		}
		if run.Err() != nil || time.Since(started) > time.Minute {
			delay = time.Second
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-s.changed:
			delay = time.Second
		case <-time.After(delay + rand.N(delay/2)):
			delay = min(5*time.Minute, delay*2)
		}
	}
}
func (s *Service) queue(ctx context.Context) {
	// Admission and approval expiry remain live while the IMAP connection
	// sleeps. Recover consumed responses only at process start.
	recoverSends := true
	for ctx.Err() == nil {
		s.op.Lock()
		more, err := s.store.AdvanceMailbox(ctx, time.Now().UTC(), mb.HourlyLimit, recoverSends)
		if err == nil {
			recoverSends = false
		}
		s.op.Unlock()
		if more && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}
func (s *Service) listen(ctx context.Context, a *mb.Account) error {
	box, err := s.driver.Open(ctx, *a)
	if err != nil {
		return err
	}
	defer box.Close()
	a.Delivery = box.Delivery()
	for ctx.Err() == nil {
		latest, err := box.Select()
		if err != nil {
			return err
		}
		if latest.Validity != a.Validity || a.Provider == mb.AgentMail && a.LastSyncedAt == nil {
			// AgentMail only establishes its initial cursor after verification.
			// UID reassignment cannot safely distinguish historical mail without IDs.
			a.Cursor = latest
		}
		for a.Next < latest.Next {
			last := a.Next + min(uint32(4095), latest.Next-a.Next-1)
			ids, err := box.UIDs(a.Next, last)
			if err != nil {
				return err
			}
			for _, id := range ids {
				item, err := box.Read(id)
				if err != nil {
					return err
				}
				s.classify(ctx, *a, &item)
				next := *a
				next.Next = id + 1
				if err = s.store.SyncMailbox(ctx, next, &item); err != nil {
					return err
				}
				a.Next = next.Next
			}
			a.Next = last + 1
		}
		now := time.Now().UTC()
		a.State, a.ErrorCode, a.LastSyncedAt = "connected", "", &now
		if err = s.store.SyncMailbox(ctx, *a, nil); err != nil {
			return err
		}
		if err = box.Wait(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}
