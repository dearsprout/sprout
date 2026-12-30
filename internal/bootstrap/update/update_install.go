package update

import (
	"context"
	"encoding/json"
	"errors"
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
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	status, err := control.StartLocked(ctx, service.Host(), control.Instance{Executable: binary, Home: cfg.Home, ConfigPath: cfg.ConfigPath, Overrides: cfg.Overrides})
	if err != nil {
		return err
	}
	if status.Version != version {
		return errors.New("unexpected service version")
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probe, "GET", status.URL+"/healthz", nil)
	if err != nil {
		return err
	}
	c := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var health struct {
		Name  string
		Ready bool
	}
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&health) != nil || health.Name != "sprout" || !health.Ready {
		return errors.New("health check failed")
	}
	return nil
}
func (cfg Options) applyUpdate(ctx context.Context, s *Record, noStart bool) error {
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
	running, err := cfg.waitIdle(ctx, s)
	if err != nil {
		return err
	}
	j := updateJournal{Binary: binary, PID: os.Getpid(), Update: *s}
	if err = j.mark(cfg.Home, "prepared"); err != nil {
		return err
	}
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
		if err := cfg.startVersion(j.Binary, m.Version); err != nil {
			return releaseinfo.Problem("update_start_failed", "新版本未通过启动检查。")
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
