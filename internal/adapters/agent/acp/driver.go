// Package acp implements Agent Client Protocol v1 over stdio.
package acp

import (
	"context"
	"os"
	"path/filepath"
	"sync"

	"github.com/dearsprout/sprout/internal/adapters/agent/internal/stdio"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

type Profile string

const (
	Qoder       Profile = "qoder"
	Antigravity Profile = "antigravity"
)

type Driver struct {
	Profile    Profile
	Path, Home string
}

var _ external.ManagedDriver = Driver{}

func (d Driver) valid() bool { return d.Profile == Qoder || d.Profile == Antigravity }

type thread struct {
	*connection
	id, remote string
	profile    Profile
	isolated   bool
	mcp        bool
	cleanup    func() error
	closing    chan struct{}
	closeOnce  sync.Once
	closeErr   error
	mu         sync.Mutex
	active     bool
	requests   map[string]permission
}

func (d Driver) Open(ctx context.Context, s external.ThreadSpec) (external.Thread, error) {
	if s.Model == "" || s.Isolated && s.Tools.URL != "" || (s.Tools.URL == "") != (s.Tools.Token == "") {
		return nil, external.Other
	}
	t, _, err := d.open(ctx, s, nil)
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (d Driver) open(ctx context.Context, s external.ThreadSpec, inspect *external.Status) (*thread, state, error) {
	var result state
	if !d.valid() {
		return nil, result, external.Other
	}
	name, bundle, prepare := "qodercli", "", qoder
	if d.Profile == Antigravity {
		name, bundle, prepare = "agy", "/Applications/Gemini.app/Contents/Helpers/agy", antigravity
	}
	path, err := stdio.Executable(d.Path, name, bundle)
	if err != nil {
		return nil, result, err
	}
	if inspect != nil {
		inspect.Path = path
	}
	home, id, remote, err := d.prepare(s)
	if err != nil {
		return nil, result, err
	}
	keep := false
	defer func() {
		if !keep && s.ThreadID == "" {
			_ = os.RemoveAll(home)
		}
	}()
	cwd, err := privateDir(home, "work")
	if err != nil {
		return nil, result, err
	}
	if files, err := os.ReadDir(cwd); err != nil || len(files) > 0 {
		return nil, result, external.Other
	}
	tmp, err := privateDir(home, "tmp")
	if err != nil {
		return nil, result, err
	}
	defer func() {
		if !keep {
			_ = os.RemoveAll(tmp)
		}
	}()
	args, err := prepare(home, s)
	if err != nil {
		return nil, result, err
	}
	cmd := stdio.Command(path, home, cwd, args...)
	cmd.Env = append(cmd.Env, "TMPDIR="+tmp)
	p, err := stdio.Start(ctx, cmd)
	if err != nil {
		return nil, result, err
	}
	defer func() {
		if !keep {
			_ = p.Close()
		}
	}()
	c := &connection{Process: p, frames: make(chan frame, 64)}
	go c.read()
	s.Opening("initialize")
	version, err := c.initialize(ctx)
	if inspect != nil {
		inspect.Version = version
	}
	if err != nil {
		return nil, result, err
	}
	params := object{"cwd": cwd, "mcpServers": []object{}}
	if s.Tools.URL != "" {
		if !c.caps.MCPCapabilities.HTTP {
			return nil, result, external.Other
		}
		server := object{"type": "http", "name": "sprout", "url": s.Tools.URL,
			"headers": []object{{"name": "Authorization", "value": "Bearer " + s.Tools.Token}}}
		// agy 1.6.4 ignores timeoutSeconds on ACP HTTP registrations.
		// Waiting for the user parks the run and closes this connection.
		if d.Profile == Qoder {
			server["timeout"] = 86400000
		}
		params["mcpServers"] = []object{server}
	}
	if sys := c.caps.SessionCapabilities.SystemPrompt; sys != nil && sys.Mode.Override != nil && s.System != "" {
		params["systemPrompt"] = object{"mode": "override", "content": []object{{"type": "text", "text": s.System}}}
	}
	method := "session/new"
	if remote != "" {
		params["sessionId"] = remote
		switch {
		case c.caps.SessionCapabilities.Resume != nil:
			method = "session/resume"
		case c.caps.LoadSession:
			method = "session/load"
		default:
			return nil, result, external.Other
		}
	}
	s.Opening(method)
	if err := c.call(ctx, method, params, &result); err != nil {
		return nil, result, err
	}
	if remote == "" {
		remote = result.SessionID
		if remote == "" || len(remote) > 4096 || writeNew(filepath.Join(home, "remote"), []byte(remote)) != nil {
			return nil, result, external.Other
		}
	} else if result.SessionID != "" && result.SessionID != remote {
		return nil, result, external.Other
	}
	t := &thread{connection: c, id: id, remote: remote, profile: d.Profile,
		isolated: s.Isolated, mcp: s.Tools.URL != "", closing: make(chan struct{})}
	if inspect == nil {
		if err := t.configure(ctx, &result, s); err != nil {
			return nil, result, err
		}
	}
	// Qoder extracts its native libraries into TMPDIR. Only the CLI's
	// actual history needs to survive the process.
	target := tmp
	if s.Isolated || s.Ephemeral {
		target = home
	}
	t.cleanup = func() error { return os.RemoveAll(target) }
	keep = true
	return t, result, nil
}

func (t *thread) ID() string                                  { return t.id }
func (t *thread) Steer(context.Context, external.Input) error { return external.ErrSteerUnsupported }
func (t *thread) Cancel(ctx context.Context) error {
	t.mu.Lock()
	active := t.active
	t.mu.Unlock()
	if !active {
		return nil
	}
	return t.Send(ctx, object{"jsonrpc": "2.0", "method": "session/cancel", "params": object{"sessionId": t.remote}})
}
func (t *thread) Close() error {
	t.closeOnce.Do(func() {
		close(t.closing)
		_ = t.Process.Close()
		t.closeErr = t.cleanup()
	})
	return t.closeErr
}
