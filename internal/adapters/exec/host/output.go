package host

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

type outputWriter struct {
	m      *Manager
	p      *process
	stderr bool
}

func (w outputWriter) Write(b []byte) (int, error) {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	n := len(b)
	p := w.p
	left := outputLimit - p.rawBytes
	if len(b) > left {
		b = b[:left]
		p.r.Result.Truncated = true
		p.r.Result.FailureKind = "output_limit"
		p.cancel()
	}
	p.rawBytes += len(b)
	p.output(w.stderr, b, false)
	w.m.notify(p)
	w.m.flushIdle(p)
	return n, nil
}

// flushIdle releases an unfinished line, such as a prompt that waits for input,
// once the program has been quiet. Until then the line can still grow into a key.
func (m *Manager) flushIdle(p *process) {
	if p.idle != nil {
		p.idle.Stop()
	}
	p.idle = time.AfterFunc(200*time.Millisecond, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if p.r.Result.Status != "running" {
			return
		}
		before := len(p.r.Output)
		p.output(false, nil, true)
		p.output(true, nil, true)
		if len(p.r.Output) != before {
			m.notify(p)
		}
	})
}

func (p *process) output(stderr bool, b []byte, final bool) {
	stream, dst := &p.stdout, &p.r.StdoutBytes
	if stderr {
		stream, dst = &p.stderr, &p.r.StderrBytes
	}
	clean := stream.Push(b, final)
	clean = clean[:min(len(clean), outputLimit-len(p.r.Output))]
	*dst = append(*dst, clean...)
	p.r.Output = append(p.r.Output, clean...)
}

func (m *Manager) List(owner hostport.Owner) []execcontract.Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []execcontract.Result{}
	if m.closed {
		return out
	}
	for _, p := range m.processes {
		if sameAgent(owner, p.r.Owner) && !p.r.Cleared {
			r := m.result(p)
			r.Stdout = ""
			r.Stderr = ""
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	return out
}

func (m *Manager) Log(owner hostport.Owner, id string, offset, limit int) (hostport.Log, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.owned(owner, id)
	if err != nil {
		return hostport.Log{}, err
	}
	if offset < 0 {
		return hostport.Log{}, execcontract.ErrInvalid
	}
	if limit == 0 {
		limit = 200
	}
	limit = max(1, min(limit, 1000))
	lines := []string{}
	if len(p.r.Output) != 0 {
		lines = strings.Split(strings.TrimSuffix(strings.ToValidUTF8(string(p.r.Output), "�"), "\n"), "\n")
	}
	start := min(offset, len(lines))
	end := min(start+limit, len(lines))
	r := m.result(p)
	r.Stdout = ""
	r.Stderr = ""
	tail := outputTail(strings.ToValidUTF8(string(p.r.Output), "�"))
	return hostport.Log{Result: r, Offset: offset, Limit: limit, Lines: append([]string{}, lines[start:end]...), NextOffset: end, TotalLines: len(lines), Tail: tail}, nil
}

// Poll drains stdout/stderr once. Completions handles pending terminal delivery.
func (m *Manager) Poll(ctx context.Context, owner hostport.Owner, id string, timeout time.Duration) (execcontract.Result, error) {
	return m.poll(ctx, owner, id, timeout, "")
}

func (m *Manager) poll(ctx context.Context, owner hostport.Owner, id string, timeout time.Duration, actionID string) (execcontract.Result, error) {
	request := fingerprint(timeout)
	timeout = max(0, min(timeout, 120*time.Second))
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return execcontract.Result{}, err
		}
		m.mu.Lock()
		if err := ctx.Err(); err != nil {
			m.mu.Unlock()
			return execcontract.Result{}, err
		}
		p, err := m.owned(owner, id)
		if err != nil {
			m.mu.Unlock()
			return execcontract.Result{}, err
		}
		if actionID != "" {
			if r, found, err := replayPoll(p, actionID, request); found || err != nil {
				m.mu.Unlock()
				return r, err
			}
			if len(p.r.Polls) >= 256 {
				m.mu.Unlock()
				return execcontract.Result{}, execcontract.ErrBusy
			}
		}
		if p.r.Result.Status != "running" && p.r.Background && !p.r.Acknowledged {
			m.mu.Unlock()
			return execcontract.Result{}, execcontract.ErrCompletionQueued
		}
		r := m.result(p)
		if len(p.r.StdoutBytes) > p.r.PollOut || len(p.r.StderrBytes) > p.r.PollErr || r.Status != "running" || timeout == 0 {
			r.Stdout = strings.ToValidUTF8(string(p.r.StdoutBytes[p.r.PollOut:]), "�")
			r.Stderr = strings.ToValidUTF8(string(p.r.StderrBytes[p.r.PollErr:]), "�")
			if actionID != "" {
				raw, e := json.Marshal(r)
				if e != nil {
					m.mu.Unlock()
					return execcontract.Result{}, e
				}
				if p.r.Polls == nil {
					p.r.Polls = map[string]pollReceipt{}
				}
				p.r.Polls[actionID] = pollReceipt{Request: request, Reply: raw}
				encoded, e := json.Marshal(p.r.Polls)
				if e != nil || len(encoded) > 2<<20 {
					delete(p.r.Polls, actionID)
					m.mu.Unlock()
					return execcontract.Result{}, execcontract.ErrBusy
				}
			}
			oldOut, oldErr := p.r.PollOut, p.r.PollErr
			p.r.PollOut = len(p.r.StdoutBytes)
			p.r.PollErr = len(p.r.StderrBytes)
			err = m.save(p)
			if err != nil {
				var published *publishedStateError
				if errors.As(err, &published) {
					// Rename published this observation, but directory sync
					// failed. Keep its in-memory twin and refuse further reads
					// until restart reconciles the durable state.
					p.err = err
				} else {
					p.r.PollOut, p.r.PollErr = oldOut, oldErr
					if actionID != "" {
						delete(p.r.Polls, actionID)
					}
				}
			}
			m.mu.Unlock()
			return r, err
		}
		changed := p.changed
		m.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return execcontract.Result{}, ctx.Err()
		case <-timer.C:
			timeout = 0
		}
	}
}

// Bound the observed merged stream without splitting a UTF-8 character.
func outputTail(text string) string {
	if len(text) > 4096 {
		text = text[len(text)-4096:]
		for len(text) > 0 && !utf8.RuneStart(text[0]) {
			text = text[1:]
		}
	}
	return text
}
