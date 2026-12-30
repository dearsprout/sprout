package https

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"sync"
	"time"
)

// Return real *tls.Conn values so net/http owns handshakes, ALPN, HTTP/2,
// deadlines and graceful shutdown just as it does for a TLS-only listener.
type sharedListener struct {
	net.Listener
	config  func() *tls.Config
	ready   chan acceptedConn
	ctx     context.Context
	cancel  context.CancelFunc
	once    sync.Once
	Timeout time.Duration
}

type acceptedConn struct {
	conn net.Conn
	err  error
}

func SharePort(l net.Listener, config func() *tls.Config) *sharedListener {
	ctx, cancel := context.WithCancel(context.Background())
	return &sharedListener{Listener: l, config: config, ready: make(chan acceptedConn), ctx: ctx, cancel: cancel, Timeout: 3 * time.Second}
}

func (l *sharedListener) Accept() (net.Conn, error) {
	l.once.Do(func() { go l.acceptLoop() })
	select {
	case item := <-l.ready:
		return item.conn, item.err
	case <-l.ctx.Done():
		return nil, net.ErrClosed
	}
}

func (l *sharedListener) Close() error {
	l.cancel()
	return l.Listener.Close()
}

func (l *sharedListener) acceptLoop() {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			select {
			case l.ready <- acceptedConn{err: err}:
				if e, ok := err.(net.Error); ok && e.Temporary() {
					continue
				}
			case <-l.ctx.Done():
			}
			return
		}
		go l.classify(c)
	}
}

func (l *sharedListener) classify(raw net.Conn) {
	// Close only connections still waiting for their first byte. After handoff,
	// a listener shutdown must leave active requests to http.Server.Shutdown.
	stop := context.AfterFunc(l.ctx, func() { raw.Close() })
	var first [1]byte
	err := raw.SetReadDeadline(time.Now().Add(l.Timeout))
	if err == nil {
		_, err = io.ReadFull(raw, first[:])
	}
	if !stop() || err != nil || raw.SetReadDeadline(time.Time{}) != nil {
		raw.Close()
		return
	}
	var c net.Conn = &prefixedConn{Conn: raw, first: first[:]}
	if first[0] == 0x16 {
		cfg := l.config()
		if cfg == nil {
			raw.Close()
			return
		}
		c = tls.Server(c, cfg)
	}
	select {
	case l.ready <- acceptedConn{conn: c}:
	case <-l.ctx.Done():
		raw.Close()
	}
}

type prefixedConn struct {
	net.Conn
	first []byte
}

func (c *prefixedConn) Read(p []byte) (int, error) {
	if len(c.first) == 0 {
		return c.Conn.Read(p)
	}
	n := copy(p, c.first)
	c.first = c.first[n:]
	return n, nil
}
