package host

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	"github.com/dearsprout/sprout/internal/shared/redact"
)

// Exec waits only for the foreground window. A request cancellation ends the
// wait, not the owned process; Close/Kill own its lifetime. Callers must arrange
// authorization and revocation separately before exposing this service.
func (m *Manager) Exec(ctx context.Context, owner hostport.Owner, req hostport.Request) (execcontract.Result, error) {
	result, fresh, err := m.start(ctx, owner, req)
	if err != nil || !fresh || result.Status != "running" {
		return result, err
	}
	yield := 10000
	if req.YieldMS != nil {
		yield = *req.YieldMS
	}
	if req.Background {
		yield = 0
	}
	return m.Await(ctx, owner, result.SessionID, yield)
}

// Start returns immediately after the process was admitted and spawned. The
// runtime uses this short operation inside its cancellation/authority fence;
// waiting for stdout or the foreground window must occur outside that lock.
func (m *Manager) Start(ctx context.Context, owner hostport.Owner, req hostport.Request) (execcontract.Result, error) {
	result, _, err := m.start(ctx, owner, req)
	return result, err
}

// Await is the foreground window, not process.poll: it never consumes output.
func (m *Manager) Await(ctx context.Context, owner hostport.Owner, id string, yield int) (execcontract.Result, error) {
	if yield < 0 || yield > 120000 {
		return execcontract.Result{}, execcontract.ErrInvalid
	}
	m.mu.Lock()
	p, err := m.owned(owner, id)
	if err != nil {
		m.mu.Unlock()
		return execcontract.Result{}, err
	}
	if p.r.Result.Status != "running" || p.r.Background {
		r, resultErr := m.result(p), p.err
		m.mu.Unlock()
		return r, resultErr
	}
	m.mu.Unlock()
	timer := time.NewTimer(time.Duration(yield) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-p.done:
	case <-timer.C:
	case <-ctx.Done():
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.r.Result.Status == "running" {
		p.r.Background = true
		p.r.Result.BackgroundedAfterMS = &yield
		if err := m.save(p); err != nil {
			p.err = err
			p.cancel()
		}
	}
	return m.result(p), errors.Join(p.err, ctx.Err())
}

func (m *Manager) start(ctx context.Context, owner hostport.Owner, req hostport.Request) (execcontract.Result, bool, error) {
	if err := validate(owner, req); err != nil {
		return execcontract.Result{}, false, err
	}
	if ctx.Err() != nil {
		return execcontract.Result{}, false, ctx.Err()
	}
	cwd, err := m.cfg.commandDir(req)
	if err != nil {
		return execcontract.Result{}, false, err
	}
	req.Cwd = cwd
	// Clone maps/pointers before retaining anything across caller mutation.
	raw, _ := json.Marshal(req)
	var cloned hostport.Request
	_ = json.Unmarshal(raw, &cloned)
	if req.Prepared != nil {
		plan := *req.Prepared
		plan.Steps = append([]execcontract.Step(nil), plan.Steps...)
		for i, step := range plan.Steps {
			plan.Steps[i].Args = append([]string(nil), step.Args...)
			plan.Steps[i].Redirects = append([]string(nil), step.Redirects...)
		}
		plan.Args = append([]string(nil), plan.Args...)
		cloned.Prepared = &plan
	} else if m.cfg.Instance != "" {
		return execcontract.Result{}, false, execcontract.ErrInvalid
	}
	cloned.Unattended = req.Unattended
	req = cloned
	id, hash := hostport.ProcessID(owner), fingerprint(req)
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return execcontract.Result{}, false, execcontract.ErrUnavailable
	}
	if p := m.processes[id]; p != nil {
		defer m.mu.Unlock()
		if p.r.Fingerprint != hash {
			return execcontract.Result{}, false, execcontract.ErrConflict
		}
		if p.r.Cleared {
			return execcontract.Result{}, false, execcontract.ErrNotFound
		}
		return m.result(p), false, p.err
	}
	running, unattended := 0, 0
	for _, p := range m.processes {
		if p.r.Result.Status == "running" {
			if p.unattended {
				unattended++
			} else {
				running++
			}
		}
	}
	if req.Unattended && unattended >= 1 || !req.Unattended && running >= m.cfg.MaxRunning || len(m.processes) >= 4096 {
		m.mu.Unlock()
		return execcontract.Result{}, false, execcontract.ErrBusy
	}
	safeCommand := redact.Explicit(req.Command)
	p := &process{unattended: req.Unattended, r: record{Owner: owner, OutputVersion: 1, Fingerprint: hash, Result: execcontract.Result{SessionID: id, Status: "running", Cwd: cwd, Resources: m.groups.budget()}, Command: &safeCommand, Started: time.Now(), PTY: req.PTY, SuppliedInput: req.Stdin != nil, Writes: map[string]inputReceipt{}}, done: make(chan struct{}), changed: make(chan struct{})}
	if err = m.save(p); err != nil {
		m.mu.Unlock()
		return execcontract.Result{}, false, err
	}
	m.processes[id] = p
	runctx, cancel := context.WithTimeout(context.Background(), m.cfg.MaxDuration)
	stopStartCancel := context.AfterFunc(ctx, cancel)
	defer stopStartCancel()
	p.cancel = cancel
	p.group, err = m.groups.create(id)
	if err == nil {
		p.cmd, p.input, p.waitProcess, p.drain, err = launch(runctx, m.cfg, req, p.group, outputWriter{m, p, false}, outputWriter{m, p, true}, &p.exit)
	}
	if err != nil {
		cancel()
		groupErr := p.group.close()
		p.r.Result.Status = "failed"
		p.r.Result.FailureKind = "launch_failed"
		if errors.Is(err, execcontract.ErrUnavailable) {
			p.r.Result.FailureKind = "unsupported_platform"
		}
		p.r.InputClosed = true
		close(p.done)
		p.err = errors.Join(groupErr, m.save(p))
		result := m.result(p)
		m.mu.Unlock()
		return result, true, errors.Join(execcontract.ErrUnavailable, err, p.err)
	}
	pid := p.cmd.Process.Pid
	p.r.PID = &pid
	if err = m.save(p); err != nil {
		// Do not let a successfully started child run untracked after a failed
		// metadata write. Existing wait/stop recovery retains the original intent.
		p.err = err
		cancel()
	}
	go m.wait(runctx, p)
	if req.Stdin != nil {
		text := *req.Stdin
		go func() { _, _ = m.write(context.Background(), owner, id, "exec-stdin", text, true, true) }()
	}
	result, resultErr := m.result(p), p.err
	m.mu.Unlock()
	return result, true, resultErr
}

func (m *Manager) wait(ctx context.Context, p *process) {
	err := p.waitProcess()
	// Stop any remaining namespace descendants before waiting for terminal I/O.
	groupKillErr := p.group.kill()
	if p.drain != nil {
		err = errors.Join(err, p.drain())
	}
	usage, groupCloseErr := p.group.finish(p.r.Result.Resources)
	oom := usage != nil && usage.OOMKills != nil && *usage.OOMKills > 0
	groupErr := errors.Join(groupKillErr, groupCloseErr)
	if p.input != nil {
		_ = p.input.Close()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p.r.InputClosed = true
	p.output(false, nil, true)
	p.output(true, nil, true)
	p.r.Result.Status = "completed"
	p.r.Result.ExitCode = p.exit.code
	p.r.SignalNumber, p.r.CoreDumped = p.exit.signal, p.exit.core
	if p.exit.signal != nil {
		p.r.Result.ExitSignal = signalName(*p.exit.signal)
	}
	if p.exit.err != nil {
		err = errors.Join(err, p.exit.err)
		if p.r.Result.FailureKind == "" {
			p.r.Result.FailureKind = "outcome_unknown"
		}
	}
	p.r.Result.Resources = usage
	if err != nil {
		p.r.Result.Status = "failed"
		if p.r.Result.FailureKind == "" {
			p.r.Result.FailureKind = "exit_error"
		}
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		p.r.Result.FailureKind = "timeout"
	}
	if oom {
		p.r.Result.FailureKind = "memory_limit"
	}
	p.r.Result.DurationMS = time.Since(p.r.Started).Milliseconds()
	p.cancel()
	p.err = errors.Join(p.err, groupErr, m.save(p))
	close(p.done)
	m.notify(p)
}

func (m *Manager) notify(p *process) { close(p.changed); p.changed = make(chan struct{}) }
func (m *Manager) result(p *process) execcontract.Result {
	r := p.r.Result
	r.Resources = copyUsage(r.Resources)
	r.Stdout = strings.ToValidUTF8(string(p.r.StdoutBytes), "�")
	r.Stderr = strings.ToValidUTF8(string(p.r.StderrBytes), "�")
	if r.Status == "running" {
		r.DurationMS = time.Since(p.r.Started).Milliseconds()
		r.Resources = p.group.usage(r.Resources)
	}
	if r.ExitCode != nil {
		n := *r.ExitCode
		r.ExitCode = &n
	}
	if r.BackgroundedAfterMS != nil {
		n := *r.BackgroundedAfterMS
		r.BackgroundedAfterMS = &n
	}
	{
		if p.r.CoreDumped != nil {
			v := *p.r.CoreDumped
			r.CoreDumped = &v
		}
		if p.r.SignalNumber != nil {
			v := *p.r.SignalNumber
			r.SignalNumber = &v
		}
		text := strings.ToValidUTF8(string(p.r.Output), "�")
		n := utf8.RuneCountInString(text)
		tail := outputTail(text)
		r.OutputChars, r.OutputTail = &n, &tail
	}
	return r
}
func (m *Manager) owned(owner hostport.Owner, id string) (*process, error) {
	if m.closed {
		return nil, execcontract.ErrUnavailable
	}
	p := m.processes[id]
	if p == nil || p.r.Cleared || !sameAgent(owner, p.r.Owner) {
		return nil, execcontract.ErrNotFound
	}
	return p, p.err
}

func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	var wait []chan struct{}
	for _, p := range m.processes {
		if p.r.Result.Status == "running" {
			p.r.Result.FailureKind = "host_closed"
			p.cancel()
			wait = append(wait, p.done)
		}
	}
	m.mu.Unlock()
	for _, done := range wait {
		<-done
	}
	return errors.Join(m.groups.close(), unlockState(m.lock), m.root.Close())
}
