package chromium

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"net"
	"sync"
)

// proxyScope owns the full upstream connection lifetime, including HTTPS
// tunnels. Revocation and document replacement cancel requests; synchronizing
// an already-authorized current document preserves its resource connections.
type proxyScope struct {
	mu          sync.Mutex
	origin      string
	sealed      bool
	closed      bool
	revoked     chan struct{}
	dials       map[*scopeDial]struct{}
	connections map[*scopedConn]struct{}
}

type scopeDial struct{ cancel context.CancelFunc }

func newProxyScope() *proxyScope {
	return &proxyScope{
		revoked:     make(chan struct{}),
		dials:       make(map[*scopeDial]struct{}),
		connections: make(map[*scopedConn]struct{}),
	}
}

func (s *proxyScope) allows(scheme, authority string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.allowsLocked(scheme, authority)
}

func (s *proxyScope) allowsLocked(scheme, authority string) bool {
	// Top-level document permissions are enforced by CDP. Public subresources
	// may use different origins; the outbound dialer still rejects private IPs.
	return !s.closed && !s.sealed
}

// seal revokes the current upstream connections before changing which
// document may browse. Only a completed policy transition can reopen it.
func (s *proxyScope) seal() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sealed = true
	s.revokeLocked()
}

func (s *proxyScope) hasOrigin(origin string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && !s.sealed && s.origin == origin
}

func (s *proxyScope) setOrigin(origin string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.origin != origin || s.sealed {
		s.origin = origin
		s.sealed = false
		s.revokeLocked()
	}
}

// adoptOrigin is only used after the engine verifies that this is the current
// document and its destination is already authorized. It does not grant access.
func (s *proxyScope) adoptOrigin(origin string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.sealed || s.origin == "" || origin == "" {
		return browsercontract.ErrUnavailable
	}
	s.origin = origin
	return nil
}

func (s *proxyScope) revocation() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revoked
}

func (s *proxyScope) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.revokeLocked()
}

func (s *proxyScope) revokeLocked() {
	close(s.revoked)
	s.revoked = make(chan struct{})
	for dial := range s.dials {
		dial.cancel()
	}
	clear(s.dials)
	for conn := range s.connections {
		_ = conn.Conn.Close()
	}
	clear(s.connections)
}

func (s *proxyScope) dial(ctx context.Context, scheme, authority string, dial func(context.Context, string) (net.Conn, error)) (net.Conn, error) {
	s.mu.Lock()
	if !s.allowsLocked(scheme, authority) {
		s.mu.Unlock()
		return nil, browsercontract.ErrBlocked
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	attempt := &scopeDial{cancel}
	s.dials[attempt] = struct{}{}
	s.mu.Unlock()

	conn, err := dial(ctx, authority)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, active := s.dials[attempt]
	delete(s.dials, attempt)
	if !active {
		if conn != nil {
			_ = conn.Close()
		}
		return nil, browsercontract.ErrBlocked
	}
	if err != nil {
		return nil, err
	}
	tracked := &scopedConn{Conn: conn, scope: s}
	s.connections[tracked] = struct{}{}
	return tracked, nil
}

type scopedConn struct {
	net.Conn
	scope *proxyScope
}

func (c *scopedConn) Close() error {
	c.scope.mu.Lock()
	defer c.scope.mu.Unlock()
	delete(c.scope.connections, c)
	return c.Conn.Close()
}
