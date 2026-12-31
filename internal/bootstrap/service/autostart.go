package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	releaseinfo "github.com/dearsprout/sprout/internal/bootstrap/release"
	"github.com/dearsprout/sprout/internal/config"
	"github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
)

const agentLabel = "local.sprout.server"
const unitName = "sprout.service"

type serviceManager struct {
	platform, home, path, domain string
	run                          func(context.Context, string, ...string) error
}

func UserManager(home string) serviceManager {
	account, _ := os.UserHomeDir()
	m := serviceManager{platform: runtime.GOOS, home: home, domain: "gui/" + strconv.Itoa(os.Getuid()), run: func(ctx context.Context, cmd string, args ...string) error {
		return exec.CommandContext(ctx, cmd, args...).Run()
	}}
	if m.platform == "darwin" {
		m.path = filepath.Join(account, "Library/LaunchAgents", agentLabel+".plist")
	} else {
		base := os.Getenv("XDG_CONFIG_HOME")
		if !filepath.IsAbs(base) {
			base = filepath.Join(account, ".config")
		}
		m.path = filepath.Join(base, "systemd/user", unitName)
	}
	return m
}

func (m serviceManager) marker(body []byte) string {
	digest := sha256.Sum256(append([]byte(m.home+"\x00"), body...))
	if m.platform == "darwin" {
		return fmt.Sprintf("<!-- Sprout %x -->\n", digest)
	}
	return fmt.Sprintf("# Sprout %x\n", digest)
}

func (m serviceManager) Owned() (bool, error) {
	raw, err := m.ownedDefinition()
	return raw != nil, err
}

func (m serviceManager) ownedDefinition() ([]byte, error) {
	st, err := os.Lstat(m.path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	conflict := errors.New("同名启动文件不属于此实例或已被修改，已取消操作。")
	if !st.Mode().IsRegular() || st.Size() > 65536 {
		return nil, conflict
	}
	raw, err := os.ReadFile(m.path)
	if err != nil {
		return nil, err
	}
	_, body, ok := bytes.Cut(raw, []byte("\n"))
	if !ok || !bytes.Equal(raw, append([]byte(m.marker(body)), body...)) {
		return nil, conflict
	}
	return raw, nil
}

// append: takes a literal path with specifiers, not a quoted command argument.
func systemdLog(home string) string {
	path := strings.ReplaceAll(filepath.Join(home, LogFile), "%", "%%")
	return "UMask=0077\nStandardOutput=append:" + path + "\nStandardError=append:" + path + "\n"
}

func (m serviceManager) definition(binary string, cfg config.Config) ([]byte, error) {
	args := []string{binary, "--home", cfg.Home}
	if cfg.ConfigPath != filepath.Join(cfg.Home, "config.yaml") {
		args = append(args, "--config", cfg.ConfigPath)
	}
	args = append(args, "run")
	// Never copy the process environment (which may contain API credentials).
	env := []string{"SPROUT_MANAGED=1"}
	for _, k := range []string{"SPROUT_LISTEN", "SPROUT_AUTH", "SPROUT_WORKSPACE_DIR", "SPROUT_CACHE_DIR", "SPROUT_DATABASE_PATH", "SPROUT_RELEASE_URL"} {
		if v := os.Getenv(k); v != "" {
			if k == "SPROUT_RELEASE_URL" {
				if _, err := releaseinfo.Address(v); err != nil {
					return nil, err
				}
			}
			env = append(env, k+"="+v)
		}
	}
	for _, s := range append(args, env...) {
		if strings.ContainsAny(s, "\n\r\x00") {
			return nil, errors.New("invalid service path or setting")
		}
	}
	var b strings.Builder
	if m.platform == "darwin" {
		esc := func(s string) string { var e strings.Builder; _ = xml.EscapeText(&e, []byte(s)); return e.String() }
		b.WriteString(`<plist version="1.0"><dict><key>Label</key><string>` + agentLabel + `</string><key>ProgramArguments</key><array>`)
		for _, arg := range args {
			b.WriteString("<string>" + esc(arg) + "</string>")
		}
		b.WriteString("</array><key>EnvironmentVariables</key><dict>")
		for _, item := range env {
			k, v, _ := strings.Cut(item, "=")
			b.WriteString("<key>" + k + "</key><string>" + esc(v) + "</string>")
		}
		b.WriteString("</dict><key>RunAtLoad</key><true/><key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>")
		b.WriteString("<key>StandardErrorPath</key><string>" + esc(filepath.Join(cfg.Home, LogFile)) + "</string></dict></plist>\n")
	} else {
		quote := func(s string) string { return strconv.Quote(strings.ReplaceAll(s, "%", "%%")) }
		b.WriteString("[Unit]\nDescription=Sprout\n[Service]\nRestart=on-failure\nRestartSec=5s\n")
		for _, item := range env {
			b.WriteString("Environment=" + quote(item) + "\n")
		}
		b.WriteString(systemdLog(cfg.Home))
		b.WriteString("ExecStart=:")
		for i, arg := range args {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(quote(arg))
		}
		b.WriteString("\n[Install]\nWantedBy=default.target\n")
	}
	return []byte(m.marker([]byte(b.String())) + b.String()), nil
}

func (m serviceManager) system(ctx context.Context, args ...string) error {
	return m.run(ctx, "systemctl", append([]string{"--user"}, args...)...)
}
func (m serviceManager) check(ctx context.Context) error {
	switch m.platform {
	case "darwin":
		return nil
	case "linux":
		if m.system(ctx, "show-environment") != nil {
			return errors.New("未找到可用的 systemd 用户会话，请登录后再试。")
		}
		return nil
	default:
		return errors.New("此系统不支持自动启动。")
	}
}
func (m serviceManager) loaded(ctx context.Context) bool {
	return m.run(ctx, "launchctl", "print", m.domain+"/"+agentLabel) == nil
}
func (m serviceManager) start(ctx context.Context) error {
	if err := m.check(ctx); err != nil {
		return err
	}
	if m.platform == "linux" {
		return m.system(ctx, "start", unitName)
	}
	if m.loaded(ctx) {
		return m.run(ctx, "launchctl", "kickstart", m.domain+"/"+agentLabel)
	}
	return m.run(ctx, "launchctl", "bootstrap", m.domain, m.path)
}
func StartManaged(ctx context.Context, home string) (bool, error) {
	m := UserManager(home)
	if ok, _ := m.Owned(); ok {
		return true, m.start(ctx)
	}
	return false, nil
}

func (m serviceManager) prepareLog() error {
	if err := EnsureHome(m.home); err != nil {
		return err
	}
	f, err := OpenLog(m.home)
	if err != nil {
		return err
	}
	return f.Close()
}

func (m serviceManager) writeSystemd(ctx context.Context, current, body []byte) error {
	if err := m.prepareLog(); err != nil {
		return err
	}
	changed := !bytes.Equal(current, body)
	if changed {
		if err := PublishCredential(m.path, body, current != nil); err != nil {
			return err
		}
	}
	err := m.system(ctx, "daemon-reload")
	if err != nil && changed {
		if current == nil {
			return errors.Join(err, os.Remove(m.path))
		}
		return errors.Join(err, PublishCredential(m.path, current, true))
	}
	return err
}

func (m serviceManager) configure(ctx context.Context, enable bool, cfg config.Config, binary string) error {
	current, err := m.ownedDefinition()
	exists := current != nil
	if err != nil {
		return err
	}
	if !enable && !exists {
		return nil
	}
	if err = m.check(ctx); err != nil {
		return err
	}
	if enable {
		body, err := m.definition(binary, cfg)
		if err != nil {
			return err
		}
		if exists && !bytes.Equal(current, body) {
			return errors.New("启动路径或环境已变化，请先关闭自动启动。")
		}
		if !exists {
			if m.platform == "darwin" && m.loaded(ctx) {
				return errors.New("已有同名启动任务。")
			}
			if err = os.MkdirAll(filepath.Dir(m.path), 0700); err != nil {
				return err
			}
		}
		if m.platform == "darwin" {
			if !exists {
				return PublishCredential(m.path, body, false)
			}
			return nil
		}
		if err = m.writeSystemd(ctx, current, body); err != nil {
			return err
		}
		if err = m.system(ctx, "enable", unitName); err != nil && !exists {
			_ = os.Remove(m.path)
		}
		return err
	}
	if m.platform == "darwin" {
		if m.loaded(ctx) {
			if err = m.run(ctx, "launchctl", "bootout", m.domain+"/"+agentLabel); err != nil {
				return err
			}
		}
	} else if err = m.system(ctx, "disable", "--now", unitName); err != nil {
		return err
	}
	if err = os.Remove(m.path); err != nil {
		return err
	}
	if m.platform == "linux" {
		return m.system(ctx, "daemon-reload")
	}
	return nil
}

func Autostart(ctx context.Context, cfg config.Config, op string, noStart bool) (control.AutostartStatus, error) {
	m := UserManager(cfg.Home)
	result := control.AutostartStatus{Manager: "launchd"}
	if m.platform == "linux" {
		result.Manager = "systemd"
	}
	if op != "status" {
		unlock, err := LockStartup(ctx, cfg.Home)
		if err != nil {
			return result, err
		}
		defer unlock()
		binary, err := os.Executable()
		if err != nil {
			return result, err
		}
		if err = m.configure(ctx, op == "enable", cfg, binary); err != nil {
			return result, err
		}
		if op == "enable" && !noStart {
			if status, e := Probe(ctx, cfg.Home); e == nil && !status.Managed {
				if err = stopLocal(ctx, cfg.Home); err != nil {
					return result, err
				}
			}
			if _, err = control.StartLocked(ctx, Host(), control.Instance{Home: cfg.Home}); err != nil {
				return result, err
			}
		}
	}
	var err error
	result.Enabled, err = m.Owned()
	if err != nil {
		return result, err
	}
	if err = m.check(ctx); err != nil {
		return result, err
	}
	if result.Enabled && m.platform == "linux" {
		result.Enabled = m.system(ctx, "is-enabled", "--quiet", unitName) == nil
	}
	status, _ := Probe(ctx, cfg.Home)
	result.Running = status.Managed
	return result, nil
}

// The transient job must outlive stop of the main service and its process group.
func (m serviceManager) Detach(ctx context.Context, binary string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// The new job starts in the manager's environment. Preserve only the
	// instance paths and listener, without copying secrets into its argv.
	for _, key := range []string{"SPROUT_DATABASE_PATH", "SPROUT_CACHE_DIR", "SPROUT_WORKSPACE_DIR", "SPROUT_LISTEN", "SPROUT_AUTH"} {
		if v := os.Getenv(key); v != "" {
			args = append(args, "--set", key+"="+v)
		}
	}
	if m.platform == "linux" {
		return m.run(ctx, "systemd-run", append([]string{"--user", "--collect", "--quiet", "--", binary}, args...)...)
	}
	return m.run(ctx, "launchctl", append([]string{"submit", "-l", agentLabel + ".maintenance." + record.NewID(), "--", binary}, args...)...)
}

func StopForUpdate(home string, rollback bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	if rollback {
		m := UserManager(home)
		if ok, _ := m.Owned(); ok && m.platform == "darwin" && m.loaded(ctx) {
			if err := m.run(ctx, "launchctl", "bootout", m.domain+"/"+agentLabel); err != nil {
				return err
			}
		}
	}
	return StopLocked(ctx, home)
}
