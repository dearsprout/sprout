package chromium

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	setup "github.com/dearsprout/sprout/internal/features/setup/contract"
)

type installation struct {
	ctx         context.Context
	dir, system string
	dist        distribution
	transport   http.RoundTripper
	mu          sync.Mutex
	item        setup.Item
	active      string
	pending     string
	repair      string
	mode        string
	remembered  bool
	verified    bool
	bytes       atomic.Int64
	done        chan struct{}
}

func NewManaged(ctx context.Context, home string, cfg Config, transport http.RoundTripper) *Launcher {
	path := cfg.Executable
	if path == "auto" || path == "disabled" {
		path = ""
	}
	system, _ := ResolveExecutable(path)
	return managed(ctx, home, cfg, transport, release(runtime.GOOS+"/"+runtime.GOARCH), system)
}

func managed(ctx context.Context, home string, cfg Config, rt http.RoundTripper, d distribution, system string) *Launcher {
	m := &installation{mode: cfg.Executable, ctx: ctx, dir: filepath.Join(home, "browser-runtime"), system: system, dist: d, transport: rt}
	l := New(cfg)
	l.install = m
	item := setup.Item{ID: "browser", Name: "Chrome for Testing", Source: "Google 官方发布", Version: chromeVersion, Supported: d.size > 0, Bytes: d.size, State: "missing"}
	switch {
	case system != "":
		item = setup.Item{ID: "browser", Name: "Chrome / Chromium", Source: "本机已有程序", Supported: true, State: "detected"}
	case cfg.Executable != "" && cfg.Executable != "auto" && cfg.Executable != "disabled":
		item.Supported, item.Reason = false, "指定的浏览器程序不可用"
	case d.size == 0:
		item.Reason = "此平台没有内置浏览器安装包"
	}
	if !item.Supported {
		item.State = "unsupported"
	}
	m.item = item
	if err := PrepareProfiles(cfg.ProfileDir); err != nil {
		m.item.State, m.item.Reason, m.item.Supported = "failed", "无法准备浏览器私有资料目录", false
		return l
	}
	if system != "" && cfg.Executable != "" && cfg.Executable != "disabled" {
		m.active, m.item.State = system, "installed"
	}
	if _, err := os.Lstat(m.dir); err != nil {
		return l
	}
	root, err := openProfileRoot(m.dir)
	if err != nil {
		return l
	}
	defer root.Close()
	// A successful probe enables future starts. Never load a path from disk.
	if entries, err := os.ReadDir(m.dir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() && strings.HasPrefix(entry.Name(), ".install-") {
				_ = root.RemoveAll(entry.Name())
			}
		}
	}
	raw, err := root.ReadFile("enabled")
	if err == nil && item.Supported && (string(raw) == "system" || d.digest != "" && string(raw) == d.digest) {
		if system != "" {
			m.active = system
		} else if string(raw) == d.digest {
			name := filepath.Join(d.folder(), d.executable)
			if st, e := root.Lstat(name); e == nil && st.Mode().IsRegular() && st.Mode().Perm() == 0700 {
				m.active = filepath.Join(m.dir, name)
			}
		}
		if m.active != "" {
			m.remembered = true
			m.item.State = "installed"
		}
	}
	return l
}

func (l *Launcher) Available() bool {
	if l.install == nil {
		return true
	}
	return l.install.executable() != ""
}
func (m *installation) executable() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mode == "disabled" {
		return ""
	}
	return m.active
}

func (l *Launcher) UnavailableError() *browsercontract.StartupError {
	m := l.install
	if m == nil {
		return &browsercontract.StartupError{Reason: browsercontract.NotEnabledMessage}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.mode == "disabled":
		return &browsercontract.StartupError{Reason: "浏览器已停用。请先在设置中改为自动检测。"}
	case m.item.State == "installing":
		return &browsercontract.StartupError{Reason: "浏览器正在启用，请用 setup.get_status 查看进度。"}
	case m.item.Reason != "":
		return &browsercontract.StartupError{Reason: m.item.Reason, Repair: m.repair}
	default:
		return &browsercontract.StartupError{Reason: browsercontract.NotEnabledMessage}
	}
}

func (m *installation) fail(err error) {
	m.verified, m.item.State, m.item.Reason, m.repair = false, "failed", err.Error(), ""
	var startup *browsercontract.StartupError
	if errors.As(err, &startup) {
		m.repair = startup.Repair
	}
}

// A runtime failure must allow setup.install to probe again. Leave the
// selection intact so a transient failure does not disable existing settings.
func (m *installation) recordLaunch(target string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active != target || m.item.State == "installing" {
		return
	}
	var startup *browsercontract.StartupError
	if errors.As(err, &startup) {
		m.fail(startup)
	} else if err == nil && m.item.State == "failed" {
		m.item.State, m.item.Reason, m.repair = "installed", "", ""
	}
}

// ApplySettings affects future launches only. The installation marker survives
// an explicit pause so removing the override restores the user's choice.
func (l *Launcher) ApplySettings(mode, agent string) {
	l.profileMu.Lock()
	defer l.profileMu.Unlock()
	l.config.UserAgent = agent
	m := l.install
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mode == mode {
		return
	}
	if filepath.IsAbs(m.mode) {
		m.system, _ = ResolveExecutable("")
		m.active = ""
		m.verified = false
	}
	m.mode = mode
	if m.item.State == "installing" || m.item.State == "failed" && !m.item.Supported {
		return
	}
	if m.system != "" {
		m.item.Reason, m.repair = "", ""
		if mode == "auto" || m.remembered {
			m.active = m.system
			m.item.State = "installed"
		} else {
			m.active = ""
			m.item.State = "detected"
		}
	}
}

func (l *Launcher) BrowserItem() setup.Item {
	m := l.install
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status()
}
func (m *installation) status() setup.Item {
	v := m.item
	v.Reason += m.repair
	if m.mode == "disabled" {
		v.State = "disabled"
		v.Reason = "浏览器已停用"
		v.Supported = false
	}
	v.Downloaded = m.bytes.Load()
	return v
}

func (l *Launcher) InstallBrowser(ctx context.Context) setup.Item {
	m := l.install
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil || m.ctx.Err() != nil || m.mode == "disabled" || !m.item.Supported || m.item.State == "installing" || m.verified {
		return m.status()
	}
	// A user may have installed the official package since the failed probe.
	// Never override an explicit executable or switch a local-only retry to a download.
	if m.item.State == "failed" && !filepath.IsAbs(m.mode) {
		if path, err := ResolveExecutable(""); err == nil {
			m.system = path
			m.item.Name, m.item.Source, m.item.Bytes, m.item.Version = "Chrome / Chromium", "本机已有程序", 0, ""
		}
	}
	m.item.State, m.item.Reason, m.repair = "installing", "", ""
	m.bytes.Store(0)
	done := make(chan struct{})
	m.done = done
	system, pending := m.system, m.pending
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(m.ctx, 15*time.Minute)
		defer cancel()
		path, version, err := l.prepareBrowser(ctx, system, pending)
		m.mu.Lock()
		defer m.mu.Unlock()
		if system != m.system {
			m.item.State = "detected"
			if m.mode == "auto" {
				m.active = m.system
			}
			return
		}
		if err != nil {
			m.active = ""
			if system == "" {
				m.pending = path
			}
			m.fail(err)
			return
		}
		m.pending = ""
		m.remembered = true
		m.active, m.item.Version, m.item.State, m.verified = path, version, "installed", true
	}()
	return m.status()
}

// The generation cancels its lifetime before waiting for the active job.
func (l *Launcher) WaitInstall() {
	m := l.install
	m.mu.Lock()
	done := m.done
	m.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (l *Launcher) prepareBrowser(ctx context.Context, system, pending string) (string, string, error) {
	m := l.install
	d := m.dist
	root, err := openProfileRoot(m.dir)
	if err != nil {
		return "", "", errStorage
	}
	defer root.Close()
	stagePath, err := os.MkdirTemp(m.dir, ".install-")
	if err != nil {
		return "", "", errStorage
	}
	name := filepath.Base(stagePath)
	defer root.RemoveAll(name)
	stage, err := root.OpenRoot(name)
	if err != nil {
		return "", "", errStorage
	}
	defer stage.Close()
	candidate, marker := system, "system"
	download := false
	if candidate == "" {
		marker = d.digest
		candidate = m.executable()
		if candidate == "" && pending != "" {
			if st, err := root.Lstat(filepath.Join(d.folder(), d.executable)); err == nil && st.Mode().IsRegular() && st.Mode().Perm() == 0700 {
				candidate = pending
			}
		}
		if candidate == "" {
			download = true
			if err := d.download(ctx, m.transport, stage, &m.bytes); err != nil {
				return "", "", err
			}
			candidate = filepath.Join(stagePath, d.folder(), d.executable)
		}
	}
	// AppArmor attaches to the real path. A random staging path would make
	// both the suggested rule and every subsequent probe ineffective. Only
	// the enabled marker below makes a verified archive usable by the daemon.
	if download && d.platform == "linux64" {
		// A stale marker may survive deletion of a previous executable.
		// It must not activate the new files on restart after a failed probe.
		if err := root.Remove("enabled"); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", "", errStorage
		}
		if err := publishBrowser(root, name, d.folder()); err != nil {
			return "", "", err
		}
		candidate = filepath.Join(m.dir, d.folder(), d.executable)
		download = false
	}
	version, err := l.probeBrowser(ctx, candidate)
	if err != nil {
		if system == "" && !download {
			return candidate, "", err
		}
		return "", "", err
	}
	if system == "" && version != chromeVersion {
		return "", "", errors.New("浏览器版本与安装清单不一致")
	}
	if ctx.Err() != nil {
		return "", "", errors.New("安装已取消")
	}
	if download {
		if err := publishBrowser(root, name, d.folder()); err != nil {
			return "", "", err
		}
		candidate = filepath.Join(m.dir, d.folder(), d.executable)
	}
	if stage.WriteFile("enabled", []byte(marker), 0600) != nil || root.Rename(filepath.Join(name, "enabled"), "enabled") != nil {
		return "", "", errStorage
	}
	return candidate, version, nil
}

func publishBrowser(root *os.Root, stage, folder string) error {
	old := filepath.Join(stage, "old")
	if err := root.Rename(folder, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errStorage
	}
	if err := root.Rename(filepath.Join(stage, folder), folder); err != nil {
		_ = root.Rename(old, folder)
		return errStorage
	}
	return nil
}

var chromeNumber = regexp.MustCompile(`^[0-9]+(\.[0-9]+){3}$`)

func (l *Launcher) probeBrowser(ctx context.Context, executable string) (string, error) {
	l.profileMu.RLock()
	defer l.profileMu.RUnlock()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cfg := l.config
	cfg.Executable = executable
	e, err := New(cfg).launch(ctx, newProxyScope())
	if err != nil {
		var startup *browsercontract.StartupError
		if errors.As(err, &startup) {
			return "", startup
		}
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return "", errors.New("浏览器启动超时")
		}
		return "", errors.New("浏览器启动失败，未能建立调试管道")
	}
	defer e.Close()
	var version browserVersion
	if err := e.pipe.call(ctx, "Browser.getVersion", "", nil, &version); err != nil {
		return "", errors.New("无法读取浏览器版本")
	}
	_, number, ok := strings.Cut(version.Product, "/")
	if !ok || !chromeNumber.MatchString(number) {
		return "", errors.New("浏览器版本格式异常")
	}
	return number, nil
}
