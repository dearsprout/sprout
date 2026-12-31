package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	releaseinfo "github.com/dearsprout/sprout/internal/bootstrap/release"
	"github.com/dearsprout/sprout/internal/bootstrap/service"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
)

func (cfg Options) waitIdle(ctx context.Context, s *Record) (bool, error) {
	s.State = "waiting"
	s.Progress = 80
	if err := s.Save(cfg.Home); err != nil {
		return false, err
	}
	wait, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		var idle bool
		err := service.Request(wait, cfg.Home, http.MethodPost, "/update/idle?id="+s.OperationID, &idle)
		if errors.Is(err, control.ErrStopped) {
			active, e := service.Active(cfg.Home)
			if e != nil {
				return false, e
			}
			if !active {
				if s.Chat || s.Automatic {
					return false, Busy()
				}
				return false, nil
			}
		} else if err != nil {
			return false, err
		} else if idle {
			return true, nil
		}
		select {
		case <-wait.Done():
			return false, releaseinfo.Problem("update_not_idle", "仍有任务、通话或浏览器窗口在使用，已取消升级。")
		case <-tick.C:
		}
	}
}

func (cfg Options) startVersion(binary, version string) error {
	const limit = 35 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	start := time.Now()
	status, err := control.StartLocked(ctx, service.Host(), control.Instance{Executable: binary, Home: cfg.Home, ConfigPath: cfg.ConfigPath, Overrides: cfg.Overrides})
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return fmt.Errorf("新进程已退出（退出码 %d）", exit.ExitCode())
		}
		if ctx.Err() != nil {
			return fmt.Errorf("等待本地管理接口 %s 超时", limit)
		}
		return errors.New("无法启动服务或连接本地管理接口")
	}
	if status.Version != version {
		return errors.New("管理接口返回的版本与目标版本不一致")
	}
	return waitReady(ctx, status, status.DirectAuth || cfg.DirectAuthEnabled(), func(ctx context.Context) (control.Status, error) { return service.Probe(ctx, cfg.Home) }, start)
}

func waitReady(ctx context.Context, expected control.Status, auth bool, probe func(context.Context) (control.Status, error), start time.Time) error {
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	stage := "HTTP /healthz"
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, expected.URL+"/healthz", nil)
		if err != nil {
			return errors.New("服务监听地址无效")
		}
		res, err := client.Do(req)
		stage = "HTTP /healthz"
		if err == nil {
			var health struct {
				Name  string
				Ready bool
			}
			ok := res.StatusCode == 200 && !auth && json.NewDecoder(res.Body).Decode(&health) == nil && health.Name == "sprout" && health.Ready
			if auth {
				ok = res.StatusCode == 401 && res.Header.Get("WWW-Authenticate") == `Bearer realm="Sprout"`
			}
			res.Body.Close()
			stage = fmt.Sprintf("HTTP /healthz（状态码 %d）", res.StatusCode)
			if ok {
				stage = "本地管理接口复核"
				current, e := probe(ctx)
				if e == nil {
					if current.PID != expected.PID || current.Version != expected.Version || current.URL != expected.URL || !current.StartedAt.Equal(expected.StartedAt) {
						return errors.New("就绪检查期间服务进程、版本或监听地址发生变化")
					}
					if current.Ready {
						return nil
					}
				}
			}
		}
		if syscall.Kill(expected.PID, 0) == syscall.ESRCH {
			return fmt.Errorf("等待%s时进程已退出", stage)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("等待%s超时（共 %s）", stage, time.Since(start).Round(time.Second))
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (cfg Options) preflight(m Manifest) error {
	target := cfg.Config
	if target.Auth == "" || target.Auth == "auto" {
		switch m.AuthDefault {
		case "", "auto", "required":
			target.Auth = m.AuthDefault
		default:
			return releaseinfo.Problem("update_invalid_manifest", "暂不支持目标版本的认证策略。")
		}
	}
	if cfg.CheckToken != nil && (target.DirectAuthEnabled() || target.ExternalAccess != nil) {
		if err := cfg.CheckToken(); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return releaseinfo.Problem("update_token_required", "目标版本需要访问令牌。请在服务主机运行 sprout access-token 并保存仅显示一次的令牌，再重试更新。")
			}
			return releaseinfo.Problem("update_token_invalid", "无法读取访问令牌，请检查令牌摘要文件和权限。")
		}
	}
	return nil
}

func (cfg Options) applyUpdate(ctx context.Context, s *Record, noStart bool) error {
	cfg.report("预检目标版本的访问认证…")
	if err := cfg.preflight(s.Release); err != nil {
		return err
	}
	download, err := cfg.download(ctx, s)
	if err != nil {
		return err
	}
	defer os.Remove(download)
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	binary, err = filepath.EvalSymlinks(binary)
	if err != nil {
		return err
	}
	unlock, err := service.LockStartup(ctx, cfg.Home)
	if err != nil {
		return err
	}
	defer unlock()
	cfg.report("等待服务空闲…")
	running, err := cfg.waitIdle(ctx, s)
	if err != nil {
		return err
	}
	j := updateJournal{Binary: binary, PID: os.Getpid(), Update: *s}
	if err = j.mark(cfg.Home, "prepared"); err != nil {
		return err
	}
	cfg.report("正在切换版本，服务将短暂中断…")
	s.State = "installing"
	s.Progress = 85
	if err = s.Save(cfg.Home); err == nil && running {
		err = service.StopForUpdate(cfg.Home, false)
	}
	if err == nil {
		err = cfg.install(ctx, &j, download, running || !noStart)
	}
	if err != nil {
		_ = os.Remove(download)
		_ = removeFile(j.stage())
		cfg.report("升级未完成，正在回滚…")
		cause := failure(err)
		if errors.Is(err, syscall.ENOSPC) {
			cause = releaseinfo.Problem("update_no_space", "磁盘空间不足，已取消升级。")
		}
		if j.Phase == "starting" {
			if err = service.StopForUpdate(cfg.Home, true); err != nil {
				return err
			}
		}
		if err = j.restore(cfg.Home); err != nil {
			return err
		}
		if err = j.complete(cfg.Home, cause); err != nil {
			return err
		}
		*s = Read(cfg.Home)
		if running {
			if e := cfg.startVersion(binary, releaseinfo.BuildVersion); e != nil {
				cause.Message += " 原文件已恢复，但旧服务启动失败：" + e.Error() + "。"
			} else {
				cause.Message += " 旧服务已恢复。"
			}
			s.Error = cause
			if s.LastResult != nil {
				s.LastResult.Error = cause
			}
			if e := s.Save(cfg.Home); e != nil {
				return errors.Join(cause, e)
			}
		}
		return cause
	}
	if err = j.complete(cfg.Home, nil); err != nil {
		return err
	}
	*s = Read(cfg.Home)
	return nil
}

func (cfg Options) install(ctx context.Context, j *updateJournal, download string, start bool) error {
	info := releaseinfo.BuildInfo()
	m := j.Update.Release
	release, err := service.Lock(cfg.Home, service.DaemonLock)
	if err != nil {
		return err
	}
	schema, err := common.FileVersion(ctx, cfg.DatabasePath)
	if errors.Is(err, os.ErrNotExist) {
		schema = 0
		err = nil
	}
	if err == nil && schema > m.Schema {
		err = releaseinfo.Problem("update_downgrade", "不能降级数据库。")
	}
	if err == nil {
		err = j.backup(cfg, m.Schema != schema || m.ConfigVersion != info.ConfigVersion)
	}
	release()
	if err != nil {
		return err
	}
	if err := copyPrivate(download, j.stage(), 0755); err != nil {
		return err
	}
	_ = os.Remove(download)
	// Run migration as its own command, without either readiness or CLI timeouts.
	args := []string{"--home", cfg.Home}
	if _, err := os.Stat(cfg.ConfigPath); err == nil {
		args = append(args, "--config", cfg.ConfigPath)
	}
	cmd := exec.CommandContext(ctx, j.stage(), append(args, "migrate")...)
	cmd.Env = append(os.Environ(), "SPROUT_MIGRATION_ID="+j.Update.OperationID)
	for k, v := range cfg.Overrides {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if err := cmd.Run(); err != nil {
		return releaseinfo.Problem("update_migration_failed", "迁移失败，已取消升级。")
	}
	if err := os.Rename(j.stage(), j.Binary); err != nil {
		return err
	}
	if err := syncDir(filepath.Dir(j.Binary)); err != nil {
		return err
	}
	if err := j.mark(cfg.Home, "starting"); err != nil {
		return err
	}
	if start {
		cfg.report("检查目标进程、管理接口和 HTTP 就绪状态…")
		if err := cfg.startVersion(j.Binary, m.Version); err != nil {
			return releaseinfo.Problem("update_start_failed", "新版本未通过启动检查："+err.Error()+"。")
		}
	}
	return j.mark(cfg.Home, "committed")
}

// Before commit the candidate answers health probes but cannot process work
// or accept public mutations. If its coordinator dies, fail closed.
func WaitForCommit(ctx context.Context, home string) error {
	for {
		j, err := LoadJournal(home)
		if err != nil || j == nil {
			return err
		}
		if j.Phase == "committed" {
			// Startup recovery and the coordinator can both finish cleanup. Recheck
			// the journal under the same lock, even when the owner is already gone.
			unlock, e := service.WaitLock(ctx, home, updateLock)
			if e != nil {
				return e
			}
			defer unlock()
			current, e := LoadJournal(home)
			if e != nil || current == nil {
				return e
			}
			if current.Phase != "committed" || current.Update.OperationID != j.Update.OperationID {
				return Busy()
			}
			return current.complete(home, nil)
		}
		if j.Phase != "starting" || j.Update.LatestVersion != releaseinfo.BuildVersion || syscall.Kill(j.PID, 0) != nil {
			// Re-read once in case commit raced the liveness probe.
			current, e := LoadJournal(home)
			if e != nil || current == nil {
				return e
			}
			if current.Phase == "committed" {
				continue
			}
			return errors.New("升级进程中断。")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
