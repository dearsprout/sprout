package host

import (
	"context"
	"errors"
	"sort"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

// Completions is a repeatable private outbox. Ack is valid only after the
// runtime durably records the result; it is not a user-message submission.
func (m *Manager) Completions(owner hostport.Owner) []execcontract.Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []execcontract.Result{}
	if m.closed {
		return out
	}
	for _, p := range m.processes {
		if sameAgent(owner, p.r.Owner) && p.r.Background && !p.r.Acknowledged && p.r.Result.Status != "running" && p.err == nil {
			out = append(out, m.result(p))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	return out
}

func (m *Manager) Ack(owner hostport.Owner, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Visible history may have been cleared before delivery. The private receipt
	// remains addressable until Ack, independently of process.read_log/list visibility.
	p := m.processes[id]
	if m.closed || p == nil || !sameAgent(owner, p.r.Owner) {
		return execcontract.ErrNotFound
	}
	if p.r.Result.Status == "running" {
		return execcontract.ErrRunning
	}
	old := p.r
	p.r.Acknowledged = true
	if p.r.Cleared {
		clearPayload(&p.r)
	}
	if err := m.save(p); err != nil {
		p.r = old
		return err
	}
	return nil
}

func clearPayload(r *record) {
	r.Output = nil
	r.Command, r.PID = nil, nil
	r.StdoutBytes, r.StderrBytes = nil, nil
	r.PollOut, r.PollErr = 0, 0
	r.Result.Stdout, r.Result.Stderr = "", ""
	r.Writes = nil
	r.Polls = nil
}

func (m *Manager) Kill(ctx context.Context, owner hostport.Owner, id string) (execcontract.Result, error) {
	m.mu.Lock()
	p, err := m.owned(owner, id)
	if err != nil {
		m.mu.Unlock()
		return execcontract.Result{}, err
	}
	if p.r.Result.Status == "running" {
		p.r.Result.FailureKind = "killed"
		p.r.StopRequested = true
		err = m.save(p)
		p.cancel()
	}
	done := p.done
	m.mu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
		return execcontract.Result{}, errors.Join(err, ctx.Err())
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.result(p), errors.Join(err, p.err)
}

func (m *Manager) Clear(owner hostport.Owner, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.owned(owner, id)
	if err != nil {
		return err
	}
	if p.r.Result.Status == "running" {
		return execcontract.ErrRunning
	}
	old := p.r
	p.r.Cleared = true
	if p.r.Acknowledged {
		clearPayload(&p.r)
	}
	if err = m.save(p); err != nil {
		p.r = old
	}
	return err
}
