// Package chromium launches an isolated upstream Chromium browser for Sprout.
package chromium

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	outbound "github.com/dearsprout/sprout/internal/shared/network"
)

type Config struct {
	RequestScreen RequestScreen
	// Executable selects a system-installed Chrome or Chromium binary.
	// An empty value searches PATH and the standard macOS application paths.
	Executable string
	UserAgent  string
	// ProfileDir is an optional daemon-owned directory for temporary profiles.
	// An empty value uses the system temporary directory without startup cleanup.
	ProfileDir string
	Network    outbound.Route
}

type Launcher struct {
	install    *installation
	config     Config
	profileMu  sync.RWMutex
	testTarget string
	testHosts  map[string]string
}

func New(config Config) *Launcher {
	return &Launcher{config: config}
}

var _ browsercontract.Launcher = (*Launcher)(nil)
var _ browsercontract.Engine = (*engine)(nil)

func (l *Launcher) Launch(ctx context.Context) (browsercontract.Engine, error) {
	e, err := l.launch(ctx, newProxyScope())
	if err != nil {
		return nil, err
	}
	return e, nil
}

func (l *Launcher) launch(ctx context.Context, scope *proxyScope) (*engine, error) {
	return l.launchAtScale(ctx, scope, 1)
}

func (l *Launcher) launchAtScale(ctx context.Context, scope *proxyScope, scale int) (*engine, error) {
	l.profileMu.RLock()
	defer l.profileMu.RUnlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	target := l.config.Executable
	if l.install != nil {
		target = l.install.executable()
		if target == "" {
			return nil, l.UnavailableError()
		}
	}
	e, err := l.start(ctx, scope, scale, target)
	if l.install != nil {
		l.install.recordLaunch(target, err)
	}
	return e, err
}

func (l *Launcher) start(ctx context.Context, scope *proxyScope, scale int, target string) (*engine, error) {
	executable, err := ResolveExecutable(target)
	if err != nil {
		return nil, &browsercontract.StartupError{Reason: "浏览器启动失败，找不到可执行的浏览器程序。请检查程序路径和执行权限后重新启用。"}
	}
	route := l.config.Network
	profile, err := createProfile(l.config.ProfileDir)
	if err != nil {
		return nil, &browsercontract.StartupError{Reason: "浏览器启动失败，无法创建私有资料目录。请检查目录权限和剩余空间。"}
	}
	e := &engine{
		profile:        profile,
		userAgent:      l.config.UserAgent,
		managedProfile: l.config.ProfileDir != "",
		network:        egress{testTarget: l.testTarget, testHosts: l.testHosts, resolver: nil, route: route, scope: scope},
		slot:           make(chan struct{}, 1),
		closed:         make(chan struct{}),
	}
	e.documents = newDocumentGuard(&e.pipe)
	e.documents.startScreen(ctx, l.config.RequestScreen)
	e.pipe.handleFrame = e.handleCDPFrame
	ok := false
	defer func() {
		if !ok {
			e.Close()
		}
	}()
	proxy, closeProxy, err := e.network.start(ctx)
	if err != nil {
		return nil, &browsercontract.StartupError{Reason: "浏览器启动失败，无法建立本机网络代理。请检查本机网络权限。"}
	}
	e.closeProxy = closeProxy
	var diag startupFailure
	if err := e.startProcess(executable, proxy, scale, &diag); err != nil {
		return nil, &browsercontract.StartupError{Reason: "浏览器启动失败，无法创建浏览器进程或调试管道。请检查程序权限和系统资源。"}
	}
	e.pipe.start()
	startup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := e.attach(startup); err != nil {
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return nil, err
		}
		e.Close() // Wait for the last diagnostics before classifying the exit.
		return nil, diag.diagnosis(executable, diag.sandbox && userNamespacesRestricted())
	}
	e.stopLifecycle = context.AfterFunc(ctx, e.Close)
	// The callback only reads stopLifecycle after it has been assigned.
	close(e.attached)
	ok = true
	return e, nil
}

// ResolveExecutable finds a supported host browser without starting it.
func ResolveExecutable(configured string) (string, error) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return "", fmt.Errorf("%w: Chromium execution requires Linux or macOS", browsercontract.ErrUnavailable)
	}
	if configured != "" {
		path, err := exec.LookPath(configured)
		if err != nil {
			return "", fmt.Errorf("%w: configured Chromium executable not found", browsercontract.ErrUnavailable)
		}
		return path, nil
	}
	if runtime.GOOS == "linux" && userNamespacesRestricted() {
		// Ubuntu ships an AppArmor profile for the packaged binary.
		if path, err := exec.LookPath("/opt/google/chrome/chrome"); err == nil {
			return path, nil
		}
	}
	candidates := []string{
		"chromium", "chromium-browser", "google-chrome", "google-chrome-stable",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
	}
	for _, candidate := range candidates {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("%w: install Chrome or Chromium", browsercontract.ErrUnavailable)
}

type engine struct {
	profile        string
	userAgent      string
	managedProfile bool
	network        egress
	closeProxy     func()
	pipe           protocol
	documents      *documentGuard
	live           liveScreencast
	cmd            *exec.Cmd
	exited         chan struct{}
	attached       chan struct{}
	closed         chan struct{}
	slot           chan struct{}
	stopLifecycle  func() bool
	closeOnce      sync.Once

	// The action slot also owns the current observation's references.
	livePointer livePointerState
	pointer     pointerState
	refPrefix   string
	world       int
	loader      string
	refs        map[string]int
	manualEpoch uint64
	manualWorld liveDocumentWorld
}

func (e *engine) startProcess(executable, proxy string, scale int, probe *startupFailure) error {
	browserRead, sproutWrite, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("%w: open Chromium control pipe", browsercontract.ErrUnavailable)
	}
	defer browserRead.Close()
	e.pipe.in = sproutWrite
	sproutRead, browserWrite, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("%w: open Chromium reply pipe", browsercontract.ErrUnavailable)
	}
	defer browserWrite.Close()
	e.pipe.out = sproutRead
	e.pipe.reader = bufio.NewReader(sproutRead)
	args := []string{
		"--headless",
		"--remote-debugging-pipe",
		"--user-data-dir=" + e.profile,
		"--disk-cache-dir=" + e.profile + "/Cache",
		"--proxy-server=http://" + proxy,
		"--proxy-bypass-list=<-loopback>",
		"--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
		"--disable-quic",
		"--disable-http2",
		"--site-per-process",
		"--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--disable-features=MediaRouter,DialMediaRouteProvider,BackForwardCache",
		"--disable-background-networking",
		"--disable-component-update",
		"--disable-crash-reporter",
		"--disable-domain-reliability",
		"--disable-extensions",
		"--disable-sync",
		"--no-default-browser-check",
		"--no-first-run",
		"--password-store=basic",
		"--use-mock-keychain",
		"--mute-audio",
	}
	// Match the compositor and emulated scales for site-isolated subframes.
	if scale != 1 {
		args = append(args, fmt.Sprintf("--force-device-scale-factor=%d", scale))
	}
	args = append(args, "about:blank")
	cmd := exec.Command(executable, args...)
	cmd.ExtraFiles = []*os.File{browserRead, browserWrite}
	var launchGate *os.File
	if e.managedProfile {
		readyRead, readyWrite, err := os.Pipe()
		if err != nil {
			return fmt.Errorf("%w: open Chromium startup gate", browsercontract.ErrUnavailable)
		}
		defer readyRead.Close()
		defer readyWrite.Close()
		launchGate = readyWrite
		// The child waits on descriptor 5 until its group has been recorded.
		// If Sprout exits first, EOF prevents the browser from ever starting.
		const waitForRecord = `IFS= read -r sprout_ready <&5 && [ "$sprout_ready" = ready ] || exit 1
exec 5<&-
exec "$@"`
		cmd = exec.Command("/bin/sh", append([]string{"-c", waitForRecord, "sprout-chromium", executable}, args...)...)
		cmd.ExtraFiles = []*os.File{browserRead, browserWrite, readyRead}
	}
	temporary := e.profile
	if runtime.GOOS == "linux" {
		// Chromium puts its singleton socket under TMPDIR and aborts when the
		// path exceeds 107 bytes. A relative directory keeps it short.
		cmd.Dir, temporary = e.profile, "."
	}
	cmd.Env = []string{"HOME=" + e.profile, "TMPDIR=" + temporary, "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	for _, value := range os.Environ() {
		if strings.HasPrefix(value, "LANG=") || strings.HasPrefix(value, "LC_") {
			cmd.Env = append(cmd.Env, value)
		}
	}
	// Own the pipe so cmd.Wait never waits on descendants holding stderr.
	stderr, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer writer.Close()
	cmd.Stderr = writer
	isolateProcess(cmd)
	if err := cmd.Start(); err != nil {
		stderr.Close()
		return fmt.Errorf("%w: start Chromium", browsercontract.ErrUnavailable)
	}
	e.cmd = cmd
	e.exited = make(chan struct{})
	e.attached = make(chan struct{})
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		probe.read(stderr, e.attached)
	}()
	go func() {
		_ = cmd.Wait()
		select {
		case <-e.attached:
		default:
			// Give a failed startup time to drain buffered diagnostics even
			// if a child retained stderr. Normal shutdown closes immediately.
			select {
			case <-drained:
			case <-time.After(50 * time.Millisecond):
			}
		}
		stderr.Close()
		<-drained
		close(e.exited)
		// Startup owns cleanup until the engine has handed off.
		select {
		case <-e.attached:
			e.close("process_exited")
		case <-e.closed:
		}
	}()
	if launchGate != nil {
		if err := setProfileGroup(e.profile, cmd.Process.Pid); err != nil {
			return fmt.Errorf("%w: record Chromium process group", browsercontract.ErrUnavailable)
		}
		if _, err := launchGate.WriteString("ready\n"); err != nil {
			return fmt.Errorf("%w: release Chromium startup gate", browsercontract.ErrUnavailable)
		}
	}
	return nil
}

func (e *engine) attach(ctx context.Context) error {
	var targets struct {
		Infos []struct {
			ID   string `json:"targetId"`
			Type string `json:"type"`
		} `json:"targetInfos"`
	}
	if err := e.pipe.call(ctx, "Target.getTargets", "", nil, &targets); err != nil {
		return err
	}
	var targetID string
	for _, target := range targets.Infos {
		if target.Type == "page" {
			targetID = target.ID
			break
		}
	}
	if targetID == "" {
		var target struct {
			ID string `json:"targetId"`
		}
		if err := e.pipe.call(ctx, "Target.createTarget", "", map[string]string{"url": "about:blank"}, &target); err != nil {
			return err
		}
		targetID = target.ID
	}
	e.documents.setTarget(targetID)
	var session struct {
		ID string `json:"sessionId"`
	}
	if err := e.pipe.call(ctx, "Target.attachToTarget", "", map[string]any{
		"targetId": targetID, "flatten": true,
	}, &session); err != nil {
		return err
	}
	e.documents.setSession(session.ID)
	if err := e.configureUserAgent(ctx, session.ID); err != nil {
		return err
	}
	if err := e.pipe.call(ctx, "Target.setAutoAttach", "", map[string]any{
		"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true,
		"filter": []map[string]any{{"type": "page"}, {"exclude": true}},
	}, nil); err != nil {
		return err
	}
	if err := e.pipe.call(ctx, "Browser.setDownloadBehavior", "", map[string]string{"behavior": "deny"}, nil); err != nil {
		return err
	}
	if err := e.pageCommand(ctx, "Page.enable", nil, nil); err != nil {
		return err
	}
	if err := e.pageCommand(ctx, "Page.setInterceptFileChooserDialog", map[string]bool{"enabled": true}, nil); err != nil {
		return err
	}
	return e.pageCommand(ctx, "Emulation.setDeviceMetricsOverride", viewportMetrics(e.documents.viewport), nil)
}

func (e *engine) Disconnected() <-chan struct{} { return e.pipe.done }

func (e *engine) Close() { e.close("closed") }

func (e *engine) close(reason string) {
	e.closeOnce.Do(func() {
		e.pipe.stop(browsercontract.ErrUnavailable, reason)
		close(e.closed)
		if e.attached != nil {
			select {
			case <-e.attached:
				e.stopLifecycle()
			default:
			}
		}
		if e.documents != nil && e.documents.screenCancel != nil {
			e.documents.screenCancel()
		}
		if e.documents != nil {
			e.documents.stopScreen()
		}
		if e.pipe.readerDone != nil {
			<-e.pipe.readerDone
		}
		if e.exited != nil {
			timer := time.NewTimer(600 * time.Millisecond)
			defer timer.Stop()
			forced := false
			select {
			case <-e.exited:
			case <-timer.C:
				forced = true
				killProcess(e.cmd)
				<-e.exited
			}
			// Wait has published ProcessState and stop retained the first pipe
			// failure. Do not log raw protocol errors, arguments or page data.
			level := slog.LevelInfo
			if e.pipe.stopReason != "closed" || forced {
				level = slog.LevelWarn
			}
			state := e.cmd.ProcessState
			slog.Log(context.Background(), level, "Chromium stopped", "pid", e.cmd.Process.Pid,
				"reason", e.pipe.stopReason, "exit_code", state.ExitCode(), "status", state.String(), "forced", forced)
		}
		if e.closeProxy != nil {
			e.closeProxy()
		}
		group := 0
		if e.cmd != nil {
			group = e.cmd.Process.Pid
		}
		releaseProfile(e.profile, group, e.managedProfile)
	})
}

func (e *engine) enter(ctx context.Context) (func(), error) {
	select {
	case e.slot <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-e.closed:
		return nil, browsercontract.ErrUnavailable
	}
	release := func() { <-e.slot }
	select {
	case <-e.closed:
		release()
		return nil, browsercontract.ErrUnavailable
	default:
		return release, nil
	}
}

func (e *engine) pageCommand(ctx context.Context, method string, params, result any) error {
	return e.pipe.call(ctx, method, e.documents.rootSession(), params, result)
}
