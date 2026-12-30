package host

import hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

import (
	"context"
	"errors"
	"time"
	"unicode/utf8"
)

func (m *Manager) Write(ctx context.Context, owner hostport.Owner, id, actionID, data string, eof bool) (hostport.InputResult, error) {
	if len(data) > 64<<10 || !utf8.ValidString(data) {
		return hostport.InputResult{}, execcontract.ErrInvalid
	}
	return m.write(ctx, owner, id, actionID, data, eof, false)
}

func (m *Manager) SendKeys(ctx context.Context, owner hostport.Owner, id, actionID string, keys []string, eof bool) (hostport.InputResult, error) {
	data, err := hostport.EncodeKeys(keys)
	if err != nil {
		return hostport.InputResult{}, err
	}
	m.mu.Lock()
	p, err := m.owned(owner, id)
	if err == nil && !p.r.PTY {
		err = execcontract.ErrInvalid
	}
	m.mu.Unlock()
	if err != nil {
		return hostport.InputResult{}, err
	}
	return m.write(ctx, owner, id, actionID, string(data), eof, false)
}

func (m *Manager) write(ctx context.Context, owner hostport.Owner, id, actionID, data string, eof, supplied bool) (hostport.InputResult, error) {
	if actionID == "" || len(actionID) > 512 {
		return hostport.InputResult{}, execcontract.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return hostport.InputResult{}, err
	}
	m.mu.Lock()
	p, err := m.owned(owner, id)
	m.mu.Unlock()
	if err != nil {
		return hostport.InputResult{}, err
	}
	p.inputMu.Lock()
	defer p.inputMu.Unlock()
	m.mu.Lock()
	p, err = m.owned(owner, id)
	if err != nil {
		m.mu.Unlock()
		return hostport.InputResult{}, err
	}
	hash := fingerprint(struct {
		Data     string
		EOF      bool
		Supplied bool
	}{data, eof, supplied})
	if previous, ok := p.r.Writes[actionID]; ok {
		m.mu.Unlock()
		if previous.Hash != hash {
			return hostport.InputResult{}, execcontract.ErrConflict
		}
		if !previous.Done {
			return hostport.InputResult{}, execcontract.ErrOutcomeUnknown
		}
		return previous.Result, nil
	}
	if p.r.Result.Status != "running" || p.r.InputClosed || p.input == nil || p.r.SuppliedInput && !supplied {
		m.mu.Unlock()
		return hostport.InputResult{}, execcontract.ErrInputClosed
	}
	if len(p.r.Writes) >= 256 {
		m.mu.Unlock()
		return hostport.InputResult{}, execcontract.ErrBusy
	}
	// PTYs have no half-close; send_keys c-d is the explicit terminal EOF
	// gesture. eof=true cannot promise a pipe-like close while retaining output.
	if p.r.PTY && eof {
		m.mu.Unlock()
		return hostport.InputResult{}, execcontract.ErrInvalid
	}
	p.r.Writes[actionID] = inputReceipt{Hash: hash}
	if err = m.save(p); err != nil {
		delete(p.r.Writes, actionID)
		m.mu.Unlock()
		return hostport.InputResult{}, err
	}
	input := p.input
	m.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err = input.SetWriteDeadline(deadline); err != nil {
		return hostport.InputResult{}, execcontract.ErrOutcomeUnknown
	}
	n, writeErr := input.Write([]byte(data))
	closed := false
	if eof {
		closed = true
		writeErr = errors.Join(writeErr, input.Close())
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if closed {
		p.r.InputClosed = true
	}
	result := hostport.InputResult{SessionID: id, BytesWritten: n, StdinClosed: closed}
	if writeErr != nil { // a prefix may have reached the program; never resend it
		_ = m.save(p)
		return result, execcontract.ErrOutcomeUnknown
	}
	p.r.Writes[actionID] = inputReceipt{Hash: hash, Done: true, Result: result}
	if err = m.save(p); err != nil {
		p.err = err
		return result, execcontract.ErrOutcomeUnknown
	}
	return result, nil
}

// InputReceipt only recovers a finished input action. Absence and an intent
// without a recorded outcome never write or close stdin a second time.
func (m *Manager) InputReceipt(owner hostport.Owner, id, actionID, data string, eof bool) (hostport.InputResult, bool, error) {
	if actionID == "" || len(actionID) > 512 {
		return hostport.InputResult{}, false, execcontract.ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.owned(owner, id)
	if err != nil {
		return hostport.InputResult{}, false, err
	}
	previous, found := p.r.Writes[actionID]
	if !found {
		return hostport.InputResult{}, false, nil
	}
	hash := fingerprint(struct {
		Data     string
		EOF      bool
		Supplied bool
	}{data, eof, false})
	if previous.Hash != hash {
		return hostport.InputResult{}, false, execcontract.ErrConflict
	}
	if !previous.Done {
		return hostport.InputResult{}, false, execcontract.ErrOutcomeUnknown
	}
	if previous.Result.SessionID != id || previous.Result.BytesWritten < 0 || previous.Result.BytesWritten > len(data) || previous.Result.StdinClosed != eof {
		return hostport.InputResult{}, false, execcontract.ErrInvalid
	}
	return previous.Result, true, nil
}
