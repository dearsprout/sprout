package connector

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type pollState struct {
	active int
	last   time.Time
	wake   chan struct{}
}
type pendingRequest struct {
	cc.DeviceRequest
	installation string
	done         chan struct{}
	result       *cc.DeviceResult
	delivered    bool
}
type deviceHub struct {
	mu      sync.Mutex
	polls   map[string]*pollState
	pending map[string]*pendingRequest
	timeout time.Duration
}

func newDeviceHub() *deviceHub {
	return &deviceHub{polls: map[string]*pollState{}, pending: map[string]*pendingRequest{}, timeout: 30 * time.Second}
}
func (s *pollState) online() bool {
	return s != nil && (s.active > 0 || time.Since(s.last) <= 10*time.Second)
}

func (h *deviceHub) poll(ctx context.Context, id string, wait time.Duration) []cc.DeviceRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.polls[id]
	if p == nil {
		p = &pollState{wake: make(chan struct{})}
		h.polls[id] = p
	}
	p.active++
	p.last = time.Now()
	defer func() { p.active--; p.last = time.Now() }()
	deadline := time.NewTimer(min(wait, 25*time.Second))
	defer deadline.Stop()
	for {
		var result []cc.DeviceRequest
		for _, r := range h.pending {
			if r.installation == id && r.result == nil && time.Now().Before(r.ExpiresAt) {
				r.delivered = true
				result = append(result, r.DeviceRequest)
			}
		}
		if len(result) > 0 || wait <= 0 {
			return result
		}
		wake := p.wake
		h.mu.Unlock()
		select {
		case <-wake:
			h.mu.Lock()
		case <-ctx.Done():
			h.mu.Lock()
			return nil
		case <-deadline.C:
			h.mu.Lock()
			return nil
		}
	}
}

func (h *deviceHub) complete(id, key string, result cc.DeviceResult) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	req := h.pending[key]
	if req == nil || req.installation != id || !req.delivered || !time.Now().Before(req.ExpiresAt) {
		return cc.ErrDeviceConflict
	}
	if req.result != nil {
		return nil
	}
	if result.Status == "ok" {
		if len(result.Output) == 0 || result.Output[0] != '{' || !json.Valid(result.Output) {
			return cc.ErrInvalidInvocation
		}
	} else if !slices.Contains([]string{"denied", "failed", "not_found", "unsupported"}, result.Status) || result.Output != nil {
		return cc.ErrInvalidInvocation
	}
	req.result = &result
	close(req.done)
	return nil
}

func (h *deviceHub) revokeLocked(id, cap string) {
	for key, r := range h.pending {
		if (id == "" || r.installation == id) && r.Capability == cap && r.result == nil {
			delete(h.pending, key)
			close(r.done)
		}
	}
}

// Caller holds mu through the final authorization check and insertion. A
// disconnect cannot leave a just-authorized request in the next poll.
func (h *deviceHub) enqueueLocked(id string, r cc.DeviceRequest) *pendingRequest {
	p := h.polls[id]
	if !p.online() {
		return nil
	}
	r.ID = auth.NewID()
	r.ExpiresAt = time.Now().UTC().Add(h.timeout)
	req := &pendingRequest{DeviceRequest: r, installation: id, done: make(chan struct{})}
	h.pending[r.ID] = req
	close(p.wake)
	p.wake = make(chan struct{})
	return req
}

func (h *deviceHub) await(ctx context.Context, r *pendingRequest) (cc.DeviceResult, error) {
	timer := time.NewTimer(time.Until(r.ExpiresAt))
	defer timer.Stop()
	select {
	case <-r.done:
	case <-timer.C:
	case <-ctx.Done():
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.result != nil {
		// Keep only an ID tombstone through expiry, so duplicate receipts return 204.
		result := *r.result
		r.Input = nil
		r.result = &cc.DeviceResult{}
		time.AfterFunc(time.Until(r.ExpiresAt), func() { h.mu.Lock(); delete(h.pending, r.ID); h.mu.Unlock() })
		return result, nil
	}
	delete(h.pending, r.ID)
	if r.Write && r.delivered {
		return cc.DeviceResult{}, errors.Join(cc.ErrInvocationUnknown, cc.ErrDeviceUnknown)
	}
	return cc.DeviceResult{}, cc.ErrOffline
}

func (c *Catalog) PollDevice(ctx context.Context, id string, wait time.Duration) ([]cc.DeviceRequest, error) {
	if c.local == nil {
		return nil, cc.ErrNotFound
	}
	return c.local.hub.poll(ctx, id, wait), nil
}
func (c *Catalog) CompleteDevice(id, key string, result cc.DeviceResult) error {
	if c.local == nil {
		return cc.ErrNotFound
	}
	return c.local.hub.complete(id, key, result)
}
func (c *Catalog) DeviceCapabilities(ctx context.Context, id string) ([]cc.DeviceCapability, error) {
	if c.local == nil {
		return nil, cc.ErrNotFound
	}
	return c.local.store.DeviceCapabilities(ctx, id, "")
}
func (c *Catalog) PutDeviceCapability(ctx context.Context, v cc.DeviceCapability) (cc.DeviceCapability, error) {
	if c.local == nil {
		return v, cc.ErrNotFound
	}
	if !v.Valid() {
		return v, cc.ErrInvalidInvocation
	}
	h := c.local.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	saved, err := c.local.store.PutDeviceCapability(ctx, v)
	if err == nil && !saved.Available() {
		h.revokeLocked(v.Installation, v.Capability)
	}
	return saved, err
}
func (c *Catalog) PutDeviceSnapshot(ctx context.Context, id, cap string, raw json.RawMessage) (time.Time, error) {
	if c.local == nil {
		return time.Time{}, cc.ErrNotFound
	}
	v, err := cc.ParseDeviceSnapshot(cap, raw)
	if err != nil {
		return time.Time{}, err
	}
	return c.local.store.PutDeviceSnapshot(ctx, id, cap, v.GeneratedAt, raw)
}
