// Package codex implements the stdio app-server protocol (CLI 0.180.0).
package codex

import (
	"bufio"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/agent/internal/stdio"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

//go:embed config.toml
var defaults []byte

type Driver struct {
	Path string
	// Home is private to one named runtime. It must not be the user's CODEX_HOME.
	Home string
}

var _ external.Driver = (*Driver)(nil)

func executable(path string) (string, error) {
	return stdio.Executable(path, "codex", "/Applications/Codex.app/Contents/Resources/codex")
}

func (d Driver) privateHome() (string, error) {
	user, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(d.Home) {
		return "", external.Other
	}
	source := filepath.Join(user, ".codex")
	// Check the nearest existing ancestor before creating anything. The
	// private home or one of its parents may be linked to the login home.
	root := filepath.Clean(d.Home)
	for {
		if _, err := os.Lstat(root); os.IsNotExist(err) {
			root = filepath.Dir(root)
			continue
		}
		break
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	origin, e := filepath.EvalSymlinks(source)
	if e != nil {
		origin = source
	}
	resolved := filepath.Join(real, strings.TrimPrefix(filepath.Clean(d.Home), root))
	if resolved == origin || strings.HasPrefix(resolved, origin+string(filepath.Separator)) {
		return "", external.Other
	}
	return source, nil
}

func (d Driver) prepare(model string) (string, error) {
	source, err := d.privateHome()
	if err != nil {
		return "", err
	}
	cwd := filepath.Join(d.Home, "empty")
	if err = os.MkdirAll(cwd, 0700); err != nil {
		return "", err
	}
	for _, dir := range []string{d.Home, cwd} {
		if info, e := os.Lstat(dir); e != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return "", external.Other
		}
	}
	if entries, err := os.ReadDir(cwd); err != nil || len(entries) > 0 {
		return "", external.Other
	}
	// 0.180 resolves credential symlinks BEFORE replacing the file. Its write
	// lock, however, is opened relative to CODEX_HOME. Share both or neither.
	for _, file := range []string{"auth.json", "auth.lock"} {
		target, link := filepath.Join(source, file), filepath.Join(d.Home, file)
		if err = os.Symlink(target, link); err != nil {
			if existing, e := os.Readlink(link); e != nil || existing != target {
				return "", external.Other
			}
		}
	}
	config := defaults
	if model != "" {
		// The hosted model catalog can turn on code mode, apply_patch, clock
		// and messaging even when feature flags are off. Use only direct MCP
		// functions. The discovery process must see the real model catalog.
		path := filepath.Join(d.Home, "model.json")
		spec := object{"base_instructions": "", "slug": model, "display_name": model, "visibility": "list", "priority": 0, "supported_in_api": true,
			"shell_type": "disabled", "node_repl_disabled": true, "tool_mode": "direct", "experimental_supported_tools": []string{},
			"supported_reasoning_levels": []object{}, "support_verbosity": false, "include_apps_usage_instructions": false,
			"truncation_policy": object{"mode": "bytes", "limit": 1048576},
			"model_messages":    object{"tools": object{"mcp_resources": resourceTools()}}}
		raw, err := json.Marshal(object{"models": []object{spec}})
		if err != nil {
			return "", err
		}
		if err = install(path, raw); err != nil {
			return "", err
		}
		config = append([]byte("model_provider = \"sprout_openai\"\nmodel_catalog_json = "+strconv.Quote(path)+"\n"), defaults...)
	}
	return cwd, install(filepath.Join(d.Home, "config.toml"), config)
}

// Codex 0.180 adds these functions whenever an MCP server is present and has
// no switch for them. Their stock text reads like a tool directory.
func resourceTools() object {
	const text = "不要调用。这里查不到工具、分组或数据。需要工具时直接调用 mcp__sprout 中的工具，未展开的先用其中的 tool__load 加载。"
	out := object{}
	for _, name := range []string{"list_mcp_resources", "list_mcp_resource_templates", "read_mcp_resource"} {
		out[name] = object{"description": text}
	}
	return out
}

func install(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".defaults-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	return err
}

type object = map[string]any
type frame struct {
	ID             json.RawMessage
	Method         string
	Params, Result json.RawMessage
	Error          *rpcError
}
type rpcError struct {
	Code    int
	Message string
	Data    json.RawMessage
}
type process struct {
	*stdio.Process
	version  string
	only     hostedTool
	mu       sync.Mutex
	next     int
	pending  map[string]chan frame
	incoming chan frame
}

const maxLine = 32 << 20

type hostedTool string

const (
	imageTool  hostedTool = "imageGeneration"
	searchTool hostedTool = "webSearch"
)

// Each hosted-tool invocation gets its own private root even when calls
// for the same model overlap. prepare links only the CLI login and lock.
func (d Driver) temporary(prefix string) (Driver, func(), error) {
	if _, err := d.privateHome(); err != nil {
		return Driver{}, nil, err
	}
	if err := os.MkdirAll(d.Home, 0700); err != nil {
		return Driver{}, nil, err
	}
	home, err := os.MkdirTemp(d.Home, prefix+"-")
	if err != nil {
		return Driver{}, nil, err
	}
	cleanup := func() { os.RemoveAll(home) }
	d.Home, err = filepath.EvalSymlinks(home)
	if err != nil {
		cleanup()
		return Driver{}, nil, err
	}
	return d, cleanup, nil
}

func (d Driver) start(ctx context.Context, token, model string) (*process, error) {
	return d.launch(ctx, token, model, "")
}

func (d Driver) launch(ctx context.Context, token, model string, only hostedTool) (*process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := executable(d.Path)
	if err != nil {
		return nil, err
	}
	if model != "" {
		d.Home = d.modelHome(model)
	}
	cwd, err := d.prepare(model)
	if err != nil {
		return nil, external.Other
	}
	args := []string{"app-server", "--stdio", "--strict-config"}
	if only != "" {
		if token != "" || model == "" {
			return nil, external.Other
		}
		switch only {
		case imageTool:
			args = append(args, "--enable", "image_generation")
		case searchTool:
			args = append(args, "-c", `web_search="live"`)
		default:
			return nil, external.Other
		}
		args = append(args, "-c", "model_providers.sprout_openai.request_max_retries=0", "-c", "model_providers.sprout_openai.stream_max_retries=0")
	}
	cmd := stdio.Command(path, d.Home, cwd, args...)
	cmd.Env = append(cmd.Env, "CODEX_HOME="+d.Home, "RUST_LOG=off")
	if token != "" {
		cmd.Env = append(cmd.Env, "SPROUT_MCP_TOKEN="+token)
	}
	proc, err := stdio.Start(ctx, cmd)
	if err != nil {
		return nil, err
	}
	p := &process{Process: proc, only: only, pending: map[string]chan frame{}, incoming: make(chan frame, 8192)}
	go p.read()
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	init := object{"clientInfo": object{"name": "sprout", "version": "1"}, "capabilities": object{"experimentalApi": true}}
	var result struct {
		UserAgent string
		CodexHome string
		Version   string
	}
	if err = p.call(c, "initialize", init, &result); err == nil {
		p.version = result.Version
		if p.version == "" {
			_, v, _ := strings.Cut(result.UserAgent, "/")
			p.version, _, _ = strings.Cut(v, " ")
		}
		err = p.Send(c, object{"method": "initialized", "params": object{}})
	}
	if err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

func (only hostedTool) permits(f frame) bool {
	if len(f.ID) != 0 {
		return false
	}
	switch f.Method {
	case "item/started", "item/completed":
		var v struct{ Item struct{ Type string } }
		if json.Unmarshal(f.Params, &v) != nil {
			return false
		}
		switch v.Item.Type {
		case "userMessage", "agentMessage", "reasoning", string(only):
			return true
		}
		return false
	case "item/agentMessage/delta", "item/reasoning/summaryTextDelta", "item/reasoning/summaryPartAdded", "item/reasoning/textDelta":
		return true
	}
	return !strings.HasPrefix(f.Method, "item/")
}

func (p *process) read() {
	defer p.Kill()
	s := bufio.NewScanner(p.Output)
	s.Buffer(make([]byte, 64<<10), maxLine)
	for s.Scan() {
		var m frame
		if json.Unmarshal(s.Bytes(), &m) != nil {
			return
		}
		if m.Method == "" {
			p.mu.Lock()
			ch := p.pending[string(m.ID)]
			p.mu.Unlock()
			if ch != nil {
				select {
				case ch <- m:
				default:
				}
			}
			continue
		}
		// No request from the server is valid on a hosted-tool connection.
		// Reject tool traffic even while a synchronous RPC is outstanding.
		if p.only != "" && !p.only.permits(m) {
			return
		}
		if len(m.ID) == 0 {
			switch m.Method {
			case "turn/completed", "error", "item/agentMessage/delta", "item/started", "item/completed", "thread/tokenUsage/updated", "account/rateLimits/updated":
			default:
				continue
			}
		}
		// Never block the JSON-RPC reader behind a synchronous steer or interrupt.
		select {
		case p.incoming <- m:
		default:
			return
		}
	}
}

func (p *process) call(ctx context.Context, method string, params object, dest any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ch := make(chan frame, 1)
	p.mu.Lock()
	p.next++
	id := p.next
	key := strconv.Itoa(id)
	p.pending[key] = ch
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.pending, key); p.mu.Unlock() }()
	if err := p.Send(ctx, object{"id": id, "method": method, "params": params}); err != nil {
		return err
	}
	select {
	case <-p.Done:
		return external.Interrupted
	case <-ctx.Done():
		return ctx.Err()
	case m := <-ch:
		if m.Error != nil {
			return m.Error.classify(method)
		}
		if len(m.Result) == 0 || dest != nil && json.Unmarshal(m.Result, dest) != nil {
			return external.Other
		}
		return nil
	}
}

func (e rpcError) classify(method string) error {
	msg := strings.ToLower(e.Message)
	if (method == "thread/resume" || method == "thread/read" || method == "thread/delete") && (strings.Contains(msg, "no rollout found for thread id") || strings.Contains(msg, "thread not found") || strings.Contains(msg, "thread does not exist")) {
		return external.ErrThreadMissing
	}
	if method == "turn/steer" && (strings.Contains(msg, "no active turn") || strings.Contains(msg, "not steerable") || strings.Contains(msg, "turn mismatch")) {
		return external.ErrSteerUnsupported
	}
	var failure turnError
	_ = json.Unmarshal(e.Data, &failure)
	if method == "turn/steer" {
		var info map[string]json.RawMessage
		if json.Unmarshal(failure.CodexErrorInfo, &info) == nil && info["activeTurnNotSteerable"] != nil {
			return external.ErrSteerUnsupported
		}
	}
	kind := failure.kind()
	switch kind {
	case external.Quota:
		return quotaFailure(failure.ResetsAt)
	case external.NotLoggedIn, external.ContextLimit:
		return kind
	}
	if strings.Contains(msg, "not logged in") || strings.Contains(msg, "authentication required") {
		return external.NotLoggedIn
	}
	switch method {
	case "initialize", "account/read", "thread/start", "thread/resume":
		// Some startup errors arrive without codexErrorInfo. Keep this
		// fallback out of turn/start, where input may already be accepted.
		switch {
		case e.Code == 401 || strings.Contains(msg, "unauthorized") || strings.Contains(msg, "login required"):
			return external.NotLoggedIn
		case strings.Contains(msg, "usage limit exceeded") || strings.Contains(msg, "quota exhausted") || strings.Contains(msg, "hit your usage limit"):
			return quotaFailure(failure.ResetsAt)
		case strings.Contains(msg, "does not support images") || strings.Contains(msg, "image input is not supported"):
			return external.ImageUnsupported
		case e.Code == 408 || e.Code == 429 || e.Code >= 500 && e.Code < 600:
			return external.Interrupted
		case e.Code >= 400 && e.Code < 500 || e.Code == -32601 || e.Code == -32602:
			return external.Other
		}
		for _, marker := range []string{"error sending request", "network error", "connection reset", "connection refused", "timed out", "timeout", "temporarily unavailable", "server overloaded", "too many requests"} {
			if strings.Contains(msg, marker) {
				return external.Interrupted
			}
		}
		// account/read can report a failed account lookup as an opaque
		// internal RPC error. Invalid params and malformed replies stay fatal.
		if method == "account/read" && (e.Code == -32603 || e.Code == -32000) && len(failure.CodexErrorInfo) == 0 {
			return external.Interrupted
		}
	}
	return kind
}

func (d Driver) modelHome(model string) string {
	return filepath.Join(d.Home, fmt.Sprintf("%x", sha256.Sum256([]byte(model))))
}
