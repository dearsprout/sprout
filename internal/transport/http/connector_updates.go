package http

import (
	connectorcontract "github.com/dearsprout/sprout/internal/features/connectors/api"

	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

type connectorObservationKey struct {
	connector, kind, method, account string
}

type connectorObservation struct {
	ticket uint64
	digest [sha256.Size]byte
}

// Connector updates are process-local invalidation hints. The directory
// and account endpoints remain authoritative on entry and reconnect.
type connectorUpdates struct {
	ticket      atomic.Uint64
	mu          sync.Mutex
	revision    uint64
	known       map[connectorObservationKey]connectorObservation
	subscribers map[chan struct{}]struct{}
}

func newConnectorUpdates() *connectorUpdates {
	return &connectorUpdates{
		known:       make(map[connectorObservationKey]connectorObservation),
		subscribers: make(map[chan struct{}]struct{}),
	}
}

func (a *connectorRoutes) connectorReadTicket() uint64 {
	if a.connectorUpdates == nil {
		return 0
	}
	return a.connectorUpdates.ticket.Add(1)
}

func (a *connectorRoutes) observeConnectorEntry(ticket uint64, entry connectorcontract.Entry) {
	if ticket != 0 && entry.Available && entry.ManagementKind == connectorcontract.Auth {
		a.connectorUpdates.observe(ticket, connectorObservationKey{connector: entry.ID, kind: "directory"}, struct {
			State       connectorcontract.ConnectionState
			NeedsReauth bool
		}{entry.State, entry.NeedsReauth})
	}
}

func (u *connectorUpdates) observe(ticket uint64, key connectorObservationKey, value any) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return
	}
	digest := sha256.Sum256(encoded)
	u.mu.Lock()
	defer u.mu.Unlock()
	previous, exists := u.known[key]
	if previous.ticket >= ticket {
		return
	}
	u.known[key] = connectorObservation{ticket: ticket, digest: digest}
	if !exists || previous.digest == digest {
		return
	}
	u.publishLocked()
}

func (u *connectorUpdates) publish() {
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.publishLocked()
}

func (u *connectorUpdates) publishLocked() {
	u.revision++
	for subscriber := range u.subscribers {
		select {
		case subscriber <- struct{}{}:
		default:
		}
	}
}

func (u *connectorUpdates) current() uint64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.revision
}

func (a *connectorRoutes) streamConnectorUpdates(w http.ResponseWriter, r *http.Request) {
	select {
	case a.streams <- struct{}{}:
		defer func() { <-a.streams }()
	default:
		writeError(w, http.StatusServiceUnavailable, "capacity")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	u := a.connectorUpdates
	changed := make(chan struct{}, 1)
	u.mu.Lock()
	u.subscribers[changed] = struct{}{}
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		delete(u.subscribers, changed)
		u.mu.Unlock()
	}()
	rc := http.NewResponseController(w)
	write := func(frame string) error {
		if err := rc.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return err
		}
		defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
		if _, err := io.WriteString(w, frame); err != nil {
			return err
		}
		return rc.Flush()
	}
	frame := func(event string, revision uint64) string {
		return fmt.Sprintf("event: %s\ndata: {\"revision\":%d}\n\n", event, revision)
	}
	last := u.current()
	if write(frame("connectors.ready", last)) != nil {
		return
	}
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-changed:
			revision := u.current()
			if revision != last {
				if write(frame("connectors.updated", revision)) != nil {
					return
				}
				last = revision
			}
		case <-keepalive.C:
			if write(": keepalive\n\n") != nil {
				return
			}
		}
	}
}
