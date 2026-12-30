// Package realtime brokers scoped realtime audio calls for the local app.
package realtime

import (
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"sync"
	"time"
)

const (
	mediaTokenLifetime = time.Minute
	maxCallDuration    = 30 * time.Minute
	terminalRetention  = 10 * time.Minute
	earlyEndRetention  = time.Minute
	maxCalls           = 4
	maxCallRecords     = 128
	maxEarlyEnds       = 64
)

type callRecord struct {
	media          context.Context
	call           contract.Call
	installationID string
	opening        *contract.Opening
	provider       *RealtimeProvider
	preferredVoice string
	token          string
	tokenHash      [32]byte
	tokenUntil     time.Time
	cancel         context.CancelFunc
	upgrade        *MediaUpgrade
}

type callKey struct{ session, id string }

type Manager struct {
	bridge       SessionBridge
	daemon       context.Context
	available    func() bool
	selectCall   func(context.Context) (*RealtimeProvider, string, error)
	mu           sync.Mutex
	calls        map[callKey]*callRecord
	earlyEnds    map[callKey]contract.Call
	warming      int
	mediaCount   int
	mediaDrained chan struct{}
}

func NewManager(ctx context.Context, provider *RealtimeProvider, currentVoice func(context.Context) string, selectProvider func(context.Context) (*RealtimeProvider, error)) *Manager {
	return NewRoutedManager(ctx, func() bool { return provider != nil }, func(ctx context.Context) (*RealtimeProvider, string, error) {
		selected := provider
		if selectProvider != nil {
			var err error
			selected, err = selectProvider(ctx)
			if err != nil {
				return nil, "", err
			}
		}
		var preferred string
		if currentVoice != nil {
			preferred = currentVoice(ctx)
		}
		return selected, preferred, nil
	})
}

func NewRoutedManager(ctx context.Context, available func() bool, selectCall func(context.Context) (*RealtimeProvider, string, error)) *Manager {
	return &Manager{
		daemon: ctx, available: available, selectCall: selectCall,
		calls: make(map[callKey]*callRecord), earlyEnds: make(map[callKey]contract.Call),
	}
}

func (m *Manager) Capabilities() contract.Capabilities {
	available := m != nil && m.available != nil && m.available() && m.daemon.Err() == nil
	capabilities := contract.Capabilities{ContextAvailable: m != nil && m.bridge != nil, TranscriptPersistence: m != nil && m.bridge != nil, Available: available, Transport: "websocket", Protocol: contract.Protocol, Encoding: "pcm_s16le", SampleRate: SampleRate, Channels: 1, MaxInputBytes: MaxInputBytes}
	if !available {
		capabilities.Reason = "provider_unavailable"
	}
	return capabilities
}

// Wait drains media streams and post-call refreshes after the daemon cancels
// its lifetime. The caller sets the shutdown deadline.
func (m *Manager) Wait(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	drained := m.mediaDrained
	m.mu.Unlock()
	if drained == nil {
		return nil
	}
	select {
	case <-drained:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Manager) Start(ctx context.Context, session string, input contract.StartRequest) (contract.StartResult, bool, error) {
	if !m.Capabilities().Available {
		return contract.StartResult{}, false, contract.ErrUnavailable
	}
	if input.ID == "" {
		input.ID = recorderr.NewID()
	}
	if input.Mode == "" {
		input.Mode = contract.ModeVAD
	}
	if !validCallID(input.ID) || (input.Mode != contract.ModeVAD && input.Mode != contract.ModeManual) {
		return contract.StartResult{}, false, contract.ErrInvalid
	}
	key := callKey{session, input.ID}
	var provider *RealtimeProvider
	var selectionErr error
	var preferredVoice string
	if m.selectCall != nil {
		m.mu.Lock()
		result, handled, err := m.checkStartLocked(key, input, time.Now().UTC())
		m.mu.Unlock()
		if handled || err != nil {
			return result, false, err
		}
		provider, preferredVoice, selectionErr = m.selectCall(ctx)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.Capabilities().Available {
		return contract.StartResult{}, false, contract.ErrUnavailable
	}
	now := time.Now().UTC()
	if result, handled, err := m.checkStartLocked(key, input, now); handled || err != nil {
		return result, false, err
	}
	if selectionErr != nil || provider == nil || ctx.Err() != nil {
		return contract.StartResult{}, false, contract.ErrUnavailable
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return contract.StartResult{}, false, contract.ErrUnavailable
	}
	token := base64.RawURLEncoding.EncodeToString(secret[:])
	record := &callRecord{
		installationID: input.InstallationID,
		call:           contract.Call{ID: input.ID, SessionID: session, Mode: input.Mode, Status: contract.WaitingForMedia, ModelID: provider.modelID, SupportsTruncate: !provider.usesQwenAudioWire(), Revision: 1, CreatedAt: now, UpdatedAt: now},
		provider:       provider, preferredVoice: preferredVoice,
		token: token, tokenHash: sha256.Sum256([]byte(token)), tokenUntil: now.Add(mediaTokenLifetime),
	}
	if input.Incoming != nil {
		record.call.IncomingID = input.Incoming.ID
		record.opening = &contract.Opening{Reason: input.Incoming.Reason, Content: input.Incoming.Content}
	}
	m.calls[key] = record
	return record.startResult(), true, nil
}

func (m *Manager) checkStartLocked(key callKey, input contract.StartRequest, now time.Time) (contract.StartResult, bool, error) {
	m.pruneLocked(now)
	if ended, ok := m.earlyEnds[key]; ok {
		return contract.StartResult{Call: ended}, true, nil
	}
	if existing, ok := m.calls[key]; ok {
		if existing.call.IncomingID != "" || input.Incoming != nil || existing.call.Mode != input.Mode || existing.installationID != input.InstallationID {
			return contract.StartResult{}, false, contract.ErrConflict
		}
		return existing.startResult(), true, nil
	}
	active := 0
	for _, record := range m.calls {
		if terminal(record.call.Status) {
			continue
		}
		if input.Incoming != nil || record.call.SessionID == key.session {
			return contract.StartResult{}, false, contract.ErrConflict
		}
		active++
	}
	if active >= maxCalls || len(m.calls) >= maxCallRecords {
		return contract.StartResult{}, false, contract.ErrCapacity
	}
	return contract.StartResult{}, false, nil
}

func (r *callRecord) startResult() contract.StartResult {
	result := contract.StartResult{Call: r.call}
	if r.token != "" && r.call.Status == contract.WaitingForMedia {
		expires := r.tokenUntil
		result.MediaToken, result.MediaTokenExpiresAt = r.token, &expires
	}
	return result
}

func validCallID(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func (m *Manager) Busy() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(time.Now().UTC())
	for _, r := range m.calls {
		if !terminal(r.call.Status) {
			return true
		}
	}
	return false
}

func (m *Manager) Get(session, id string) (contract.Call, error) {
	if m == nil {
		return contract.Call{}, contract.ErrUnavailable
	}
	if !validCallID(id) {
		return contract.Call{}, contract.ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(time.Now().UTC())
	key := callKey{session, id}
	if r := m.calls[key]; r != nil {
		return r.call, nil
	}
	if ended, ok := m.earlyEnds[key]; ok {
		return ended, nil
	}
	return contract.Call{}, contract.ErrNotFound
}

func (m *Manager) End(session, id string) (contract.Call, error) {
	return m.end(session, id, false)
}

// EndBeforeStart records an early hangup after the caller checks the session.
// A start that raced that check can still be ended by the same operation.
func (m *Manager) EndBeforeStart(session, id string) (contract.Call, error) {
	return m.end(session, id, true)
}

func (m *Manager) end(session, id string, beforeStart bool) (contract.Call, error) {
	if m == nil {
		return contract.Call{}, contract.ErrUnavailable
	}
	if !validCallID(id) {
		return contract.Call{}, contract.ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	m.pruneLocked(now)
	key := callKey{session, id}
	if r := m.calls[key]; r != nil {
		m.terminalLocked(r, contract.Ended, "user_ended", now)
		return r.call, nil
	}
	if ended, ok := m.earlyEnds[key]; ok {
		return ended, nil
	}
	if !beforeStart {
		return contract.Call{}, contract.ErrNotFound
	}
	if !m.Capabilities().Available {
		return contract.Call{}, contract.ErrUnavailable
	}
	if len(m.earlyEnds) >= maxEarlyEnds {
		return contract.Call{}, contract.ErrCapacity
	}
	call := contract.Call{
		ID: id, SessionID: session, Mode: contract.ModeVAD, Status: contract.Ended, Reason: "ended_before_start",
		Revision: 1, CreatedAt: now, UpdatedAt: now, EndedAt: &now,
	}
	m.earlyEnds[key] = call
	return call, nil
}

func (m *Manager) pruneLocked(now time.Time) {
	for key, r := range m.calls {
		if m.daemon.Err() != nil {
			m.terminalLocked(r, contract.Ended, "service_stopping", now)
		} else if r.call.Status == contract.WaitingForMedia && !now.Before(r.tokenUntil) {
			m.terminalLocked(r, contract.Ended, "media_token_expired", now)
		}
		if r.call.EndedAt != nil && now.Sub(*r.call.EndedAt) >= terminalRetention {
			delete(m.calls, key)
		}
	}
	for key, ended := range m.earlyEnds {
		if now.Sub(ended.UpdatedAt) >= earlyEndRetention {
			delete(m.earlyEnds, key)
		}
	}
}

func terminal(s contract.Status) bool { return s == contract.Ended || s == contract.Failed }

func (m *Manager) terminalLocked(r *callRecord, status contract.Status, reason string, now time.Time) {
	if terminal(r.call.Status) {
		return
	}
	r.call.Status, r.call.Reason = status, reason
	r.call.UpdatedAt, r.call.EndedAt = now, &now
	r.call.Revision++
	r.token = ""
	r.upgrade = nil
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
}

// MediaUpgrade reserves one upgrade attempt. A rejected WebSocket handshake
// releases the reservation and leaves the original media token usable.
type MediaUpgrade struct {
	manager *Manager
	record  *callRecord
}

func (m *Manager) ReserveMedia(session, id, token string) (contract.Reservation, error) {
	if !m.Capabilities().Available {
		return nil, contract.ErrUnavailable
	}
	if !validCallID(id) {
		return nil, contract.ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(time.Now().UTC())
	r := m.calls[callKey{session, id}]
	if r == nil {
		return nil, contract.ErrNotFound
	}
	provided := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(provided[:], r.tokenHash[:]) != 1 {
		return nil, contract.ErrUnauthorized
	}
	if r.call.Status != contract.WaitingForMedia || r.upgrade != nil {
		return nil, contract.ErrConflict
	}
	reservation := &MediaUpgrade{manager: m, record: r}
	r.upgrade = reservation
	return reservation, nil
}

func (u *MediaUpgrade) Release() {
	u.manager.mu.Lock()
	defer u.manager.mu.Unlock()
	if u.record.upgrade == u {
		u.record.upgrade = nil
	}
}

func (u *MediaUpgrade) Commit(ctx context.Context) (contract.Stream, error) {
	m, r := u.manager, u.record
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	m.pruneLocked(now)
	if r.upgrade != u || r.call.Status != contract.WaitingForMedia || ctx.Err() != nil {
		return nil, contract.ErrConflict
	}
	mediaCtx, cancel := context.WithTimeout(ctx, maxCallDuration)
	stop := context.AfterFunc(m.daemon, cancel)
	r.cancel = func() { stop(); cancel() }
	r.upgrade = nil
	r.token = ""
	r.call.Status = contract.Connecting
	r.call.UpdatedAt = now
	r.call.Revision++
	if m.mediaCount == 0 {
		m.mediaDrained = make(chan struct{})
	}
	m.mediaCount++
	return &Media{manager: m, record: r, ctx: mediaCtx, mode: r.call.Mode}, nil
}

func (m *Manager) releaseMedia() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mediaCount--
	if m.mediaCount == 0 {
		close(m.mediaDrained)
		m.mediaDrained = nil
	}
}

// StopSession removes cached calls only after the owner's deletion commits.
func (m *Manager) StopSession(session string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, r := range m.calls {
		if key.session == session {
			m.terminalLocked(r, contract.Ended, "session_deleted", time.Now().UTC())
			delete(m.calls, key)
		}
	}
	for key := range m.earlyEnds {
		if key.session == session {
			delete(m.earlyEnds, key)
		}
	}
}
