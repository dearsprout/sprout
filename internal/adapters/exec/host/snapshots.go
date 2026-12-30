package host

import hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

import ()

import (
	"sort"
	"unicode/utf8"
)

func (m *Manager) Snapshots(owner hostport.Owner) []hostport.Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []hostport.Snapshot{}
	if m.closed {
		return out
	}
	for _, p := range m.processes {
		if !sameAgent(owner, p.r.Owner) || p.r.Cleared {
			continue
		}
		r := m.result(p)
		s := hostport.Snapshot{ID: r.SessionID, Cwd: r.Cwd, Status: r.Status, ExitCode: r.ExitCode,
			Backgrounded: p.r.Background, DurationMS: r.DurationMS,
			TotalOutputChars: utf8.RuneCountInString(r.Stdout) + utf8.RuneCountInString(r.Stderr),
			Truncated:        r.Truncated, PTY: p.r.PTY, Resources: r.Resources}
		if p.r.CoreDumped != nil {
			dumped := *p.r.CoreDumped
			s.CoreDumped = &dumped
		}
		if p.r.Command != nil {
			command := *p.r.Command
			s.Command = &command
		}
		if p.r.PID != nil {
			pid := *p.r.PID
			s.PID = &pid
		}
		if r.SignalNumber != nil {
			signal := *r.SignalNumber
			s.ExitSignal = &signal
		}
		if r.FailureKind != "" {
			failure := r.FailureKind
			s.FailureKind = &failure
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
