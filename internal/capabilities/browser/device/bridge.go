package device

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

// Bridge owns in-memory device connections, leases and command outcomes.
type Bridge struct {
	mu          sync.Mutex
	closed      bool
	digestKey   [32]byte
	connections map[string]*Connection
	leases      map[string]*leaseState
	actions     map[actionKey]*commandState
}

// Connection is a single authenticated socket incarnation. A replacement
// closes this handle even when both sockets belong to the same installation.
type Connection struct {
	bridge         *Bridge
	installationID string
	capabilities   map[Kind]bool
	ready          bool
	closed         bool
	lease          *leaseState
	changed        chan struct{}
	done           chan struct{}
}

type leaseState struct {
	value      Lease
	expiresAt  time.Time
	connection *Connection
	revision   uint64
	actionKeys []actionKey
	pending    *commandState
	references map[string]string
}

type actionKey struct{ session, run, id string }

type commandState struct {
	lease        *leaseState
	command      Command
	deadline     time.Time
	digest       [32]byte
	dispatched   bool
	acknowledged bool
	done         chan struct{}
	finished     bool
	result       Result
	err          error
}

func New() *Bridge {
	b := &Bridge{
		connections: make(map[string]*Connection),
		leases:      make(map[string]*leaseState), actions: make(map[actionKey]*commandState),
	}
	_, _ = rand.Read(b.digestKey[:])
	return b
}

// Register takes the identity verified by the transport. It replaces any prior
// connection for that installation and requires fresh local approval.
func (b *Bridge) Register(installationID string, capabilities []Kind) (*Connection, error) {
	return b.register(installationID, capabilities, true)
}

// Prepare reserves an authenticated connection, leaving it out of the device
// directory until the transport has sent its readiness frame.
func (b *Bridge) Prepare(installationID string, capabilities []Kind) (*Connection, error) {
	return b.register(installationID, capabilities, false)
}

func (b *Bridge) register(installationID string, capabilities []Kind, ready bool) (*Connection, error) {
	if !validID(installationID) || len(capabilities) == 0 || len(capabilities) > 4 {
		return nil, ErrInvalid
	}
	supported := make(map[Kind]bool, len(capabilities))
	for _, capability := range capabilities {
		if !capability.valid() || supported[capability] {
			return nil, ErrInvalid
		}
		supported[capability] = true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, ErrUnavailable
	}
	if prior := b.connections[installationID]; prior != nil {
		b.closeConnectionLocked(prior)
	} else if len(b.connections) >= maxConnections {
		return nil, ErrCapacity
	}
	connection := &Connection{
		bridge: b, installationID: installationID, capabilities: supported, changed: make(chan struct{}),
		done: make(chan struct{}), ready: ready,
	}
	b.connections[installationID] = connection
	return connection, nil
}

// Publish makes a prepared connection visible after its readiness frame.
func (c *Connection) Publish() error {
	b := c.bridge
	b.mu.Lock()
	defer b.mu.Unlock()
	if c.closed {
		return ErrUnavailable
	}
	c.ready = true
	return nil
}

func (c *Connection) InstallationID() string { return c.installationID }

type Device struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Actions  []Kind `json:"actions"`
}

func (b *Bridge) Devices() []Device {
	b.mu.Lock()
	defer b.mu.Unlock()
	devices := make([]Device, 0, len(b.connections))
	for id, conn := range b.connections {
		if !conn.ready {
			continue
		}
		entry := Device{ID: id, Provider: "ios_webview", Actions: make([]Kind, 0, len(conn.capabilities))}
		for _, kind := range []Kind{Observe, Navigate, Click, Type} {
			if conn.capabilities[kind] {
				entry.Actions = append(entry.Actions, kind)
			}
		}
		devices = append(devices, entry)
	}
	slices.SortFunc(devices, func(a, b Device) int { return strings.Compare(a.ID, b.ID) })
	return devices
}

func (b *Bridge) Available(installationID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	conn := b.connections[installationID]
	return conn != nil && conn.ready
}

// Grant establishes one foreground window's local approval for an exact origin.
// A matching retry returns the existing lease and keeps its original expiry.
func (c *Connection) Grant(scope Scope, origin string) (Lease, error) {
	return c.GrantUntil(scope, origin, time.Time{})
}

// GrantUntil additionally caps a grant at its owning run's lifetime.
func (c *Connection) GrantUntil(scope Scope, origin string, deadline time.Time) (Lease, error) {
	origin = approvedOrigin(origin)
	if !scope.valid() || origin == "" {
		return Lease{}, ErrInvalid
	}
	b := c.bridge
	b.mu.Lock()
	defer b.mu.Unlock()
	if c.closed || !c.ready {
		return Lease{}, ErrUnavailable
	}
	now := time.Now()
	if !deadline.IsZero() && !now.Before(deadline) {
		return Lease{}, ErrLease
	}
	b.pruneLocked(now)
	if c.lease != nil {
		if c.lease.value.Scope == scope && c.lease.value.Origin == origin {
			return c.lease.value, nil
		}
		return Lease{}, ErrBusy
	}
	for _, other := range b.connections {
		if other.lease != nil && other.lease.value.SessionID == scope.SessionID && other.lease.value.RunID == scope.RunID {
			return Lease{}, ErrBusy
		}
	}
	if len(b.leases) >= maxLeases {
		return Lease{}, ErrCapacity
	}
	expiresAt := now.Add(LeaseLifetime)
	if !deadline.IsZero() && deadline.Before(expiresAt) {
		expiresAt = deadline
	}
	value := Lease{ID: rand.Text(), Scope: scope, Origin: origin, ExpiresAt: expiresAt.UTC()}
	lease := &leaseState{value: value, expiresAt: expiresAt, connection: c}
	c.lease = lease
	b.leases[value.ID] = lease
	return value, nil
}

// ActiveLease reports the authorization on this exact connection incarnation.
func (c *Connection) ActiveLease() (Lease, bool) {
	b := c.bridge
	b.mu.Lock()
	defer b.mu.Unlock()
	if c.lease == nil || !time.Now().Before(c.lease.expiresAt) {
		return Lease{}, false
	}
	return c.lease.value, true
}

// Lease retrieves this connection's retained binding for cleanup after loss.
// It does not attest to current authorization.
func (c *Connection) Lease(leaseID string) (Lease, bool) {
	b := c.bridge
	b.mu.Lock()
	defer b.mu.Unlock()
	lease := b.leases[leaseID]
	if lease == nil || lease.connection != c {
		return Lease{}, false
	}
	return lease.value, true
}

// ActiveLease authorizes only the exact current unexpired scope.
func (b *Bridge) ActiveLease(installationID, leaseID string, scope Scope) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	lease := b.scopedLeaseLocked(installationID, leaseID, scope)
	return lease != nil && lease.connection.lease == lease && time.Now().Before(lease.expiresAt)
}

// Revoke removes the authenticated connection's own local approval.
func (c *Connection) Revoke(leaseID string) error {
	b := c.bridge
	b.mu.Lock()
	defer b.mu.Unlock()
	if c.closed {
		return ErrUnavailable
	}
	lease := b.leases[leaseID]
	if lease == nil || lease.connection != c {
		return ErrLease
	}
	b.retireLocked(lease, ErrLease)
	return nil
}

// Revoke ends a run's active lease when the service closes that run. It also
// closes its socket so the device can invalidate any command in transit.
func (b *Bridge) Revoke(installationID, leaseID string, scope Scope) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	lease := b.scopedLeaseLocked(installationID, leaseID, scope)
	if lease == nil {
		return ErrLease
	}
	if lease.connection.lease == lease {
		b.closeConnectionLocked(lease.connection)
	}
	return nil
}

// Done closes when the transport must drop this connection.
func (c *Connection) Done() <-chan struct{} { return c.done }

// Close retires this socket and its local approval. A replaced socket cannot
// remove the connection that replaced it.
func (c *Connection) Close() {
	b := c.bridge
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closeConnectionLocked(c)
}

func (b *Bridge) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	for _, connection := range b.connections {
		b.closeConnectionLocked(connection)
	}
	clear(b.leases)
	clear(b.actions)
}

func (b *Bridge) closeConnectionLocked(c *Connection) {
	if c.closed {
		return
	}
	if c.lease != nil {
		b.retireLocked(c.lease, ErrUnavailable)
	}
	c.closed = true
	delete(b.connections, c.installationID)
	close(c.done)
	c.signalLocked()
}

func (c *Connection) signalLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

func (b *Bridge) scopedLeaseLocked(installationID, leaseID string, scope Scope) *leaseState {
	lease := b.leases[leaseID]
	if lease == nil || lease.connection.installationID != installationID || lease.value.Scope != scope {
		return nil
	}
	return lease
}

func (b *Bridge) pruneLocked(now time.Time) {
	for id, lease := range b.leases {
		if now.Before(lease.expiresAt) {
			continue
		}
		b.retireLocked(lease, ErrLease)
		if !now.Before(lease.expiresAt.Add(retryLifetime)) {
			for _, key := range lease.actionKeys {
				delete(b.actions, key)
			}
			delete(b.leases, id)
		}
	}
}

func (b *Bridge) retireLocked(lease *leaseState, err error) {
	if lease.connection.lease != lease {
		return
	}
	lease.connection.lease = nil
	lease.references = nil
	if command := lease.pending; command != nil {
		if command.dispatched {
			b.finishLocked(command, Result{Status: OutcomeUnknown}, ErrOutcomeUnknown)
		} else {
			b.finishLocked(command, Result{Status: Rejected}, err)
		}
	}
	lease.connection.signalLocked()
}

func (b *Bridge) finishLocked(command *commandState, result Result, err error) {
	command.finished = true
	command.result = result
	command.err = err
	command.command.Args = Arguments{}
	command.lease.pending = nil
	close(command.done)
}

func (b *Bridge) digest(request Request) [32]byte {
	mac := hmac.New(sha256.New, b.digestKey[:])
	for _, value := range []string{string(request.Kind), request.Args.URL, request.Args.Ref, request.Args.Text} {
		_, _ = io.WriteString(mac, value)
		_, _ = mac.Write([]byte{0})
	}
	var digest [32]byte
	mac.Sum(digest[:0])
	return digest
}

func copyResult(result Result) Result {
	if result.Snapshot != nil {
		snapshot := *result.Snapshot
		snapshot.Elements = slices.Clone(snapshot.Elements)
		result.Snapshot = &snapshot
	}
	return result
}
