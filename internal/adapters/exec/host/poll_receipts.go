package host

import hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"time"
)

// PollAction atomically saves a consuming read and its cursor. The action ID
// comes from the runtime work/call/round, not model arguments. Retrying returns
// the original observation even if newer output or a terminal event arrived.
func (m *Manager) PollAction(ctx context.Context, owner hostport.Owner, id, actionID string, timeout time.Duration) (execcontract.Result, error) {
	if actionID == "" || len(actionID) > 512 {
		return execcontract.Result{}, execcontract.ErrInvalid
	}
	return m.poll(ctx, owner, id, timeout, actionID)
}

type pollReceipt struct {
	Request string          `json:"request"`
	Reply   json.RawMessage `json:"reply"`
}

// PollReceipt is read-only recovery; absence never consumes fresh output.
func (m *Manager) PollReceipt(owner hostport.Owner, id, actionID string, timeout time.Duration) (execcontract.Result, bool, error) {
	if actionID == "" || len(actionID) > 512 {
		return execcontract.Result{}, false, execcontract.ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.owned(owner, id)
	if err != nil {
		return execcontract.Result{}, false, err
	}
	return replayPoll(p, actionID, fingerprint(timeout))
}

func replayPoll(p *process, actionID, request string) (execcontract.Result, bool, error) {
	saved, found := p.r.Polls[actionID]
	if !found {
		return execcontract.Result{}, false, nil
	}
	if saved.Request != request {
		return execcontract.Result{}, false, execcontract.ErrConflict
	}
	result, err := decodePollReceipt(p.r.Result.SessionID, saved)
	if err != nil {
		return execcontract.Result{}, false, err
	}
	return result, true, nil
}

func decodePollReceipt(id string, saved pollReceipt) (execcontract.Result, error) {
	var r execcontract.Result
	if json.Unmarshal(saved.Reply, &r) != nil || r.SessionID != id || (r.Status != "running" && r.Status != "completed" && r.Status != "failed") {
		return execcontract.Result{}, execcontract.ErrInvalid
	}
	canonical, err := json.Marshal(r)
	if err != nil || !bytes.Equal(canonical, saved.Reply) {
		return execcontract.Result{}, execcontract.ErrInvalid
	}
	hash, err := hex.DecodeString(saved.Request)
	if err != nil || len(hash) != 32 {
		return execcontract.Result{}, execcontract.ErrInvalid
	}
	return r, nil
}

func validatePollReceipts(r *record) error {
	if len(r.Polls) > 256 {
		return execcontract.ErrInvalid
	}
	raw, err := json.Marshal(r.Polls)
	if err != nil || len(raw) > 2<<20 {
		return execcontract.ErrInvalid
	}
	for action, saved := range r.Polls {
		if action == "" || len(action) > 512 {
			return execcontract.ErrInvalid
		}
		if _, err := decodePollReceipt(r.Result.SessionID, saved); err != nil {
			return err
		}
	}
	return nil
}
