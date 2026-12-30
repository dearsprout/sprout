package record

import "sync"

// Signal broadcasts invalidations without retaining messages or subscribers.
// Take a channel before reading the authoritative state. A change racing with
// the read then remains observable until the next read.
type Signal struct {
	mu sync.Mutex
	ch chan struct{}
}

func (s *Signal) Watch() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ch == nil {
		s.ch = make(chan struct{})
	}
	return s.ch
}

func (s *Signal) Notify() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ch != nil {
		close(s.ch)
		s.ch = nil
	}
}
