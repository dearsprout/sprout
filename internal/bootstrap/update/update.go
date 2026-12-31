package update

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	outbound "github.com/dearsprout/sprout/internal/adapters/network"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	releaseinfo "github.com/dearsprout/sprout/internal/bootstrap/release"
	"github.com/dearsprout/sprout/internal/bootstrap/service"
	"github.com/dearsprout/sprout/internal/config"
	a "github.com/dearsprout/sprout/internal/features/roles/contract"
	updates "github.com/dearsprout/sprout/internal/features/updates/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
	"golang.org/x/mod/semver"
)

const updateLock = "update.lock"

type Record struct {
	updates.UpdateStatus
	Release   Manifest
	Source    string
	Pinned    bool
	Chat      bool
	Automatic bool
	Handoff   time.Time
	Download  string
}

func saveJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err = service.PublishCredential(path, b, true); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}
func (s *Record) Save(home string) error {
	return saveJSON(filepath.Join(home, "update.json"), s)
}
func Read(home string) Record {
	var s Record
	b, err := os.ReadFile(filepath.Join(home, "update.json"))
	if err != nil || json.Unmarshal(b, &s) != nil {
		s = Record{}
		s.State = "idle"
	}
	return s
}
func (s *Record) finish(err error) {
	r := &updates.UpdateResult{ID: s.OperationID, FromVersion: s.CurrentVersion, ToVersion: s.LatestVersion, Success: err == nil, FinishedAt: time.Now().UTC()}
	s.State = "idle"
	s.Progress = 100
	s.Error = nil
	if err != nil {
		s.State = "failed"
		s.Error = failure(err)
		r.Error = s.Error
	} else {
		s.CurrentVersion = s.LatestVersion
	}
	if s.Download != "" && filepath.Base(s.Download) == ".sprout-download-"+s.OperationID {
		_ = os.Remove(s.Download)
	}
	s.Download = ""
	s.OperationID = ""
	s.LastResult = r
	s.Chat = false
	s.Automatic = false
	s.Handoff = time.Time{}
}
func (cfg Options) report(line string) {
	if cfg.progress != nil {
		cfg.progress(line)
	}
}
func busyAt(home string) error {
	phase := map[string]string{"checking": "检查版本", "downloading": "下载或校验升级文件", "waiting": "等待服务空闲", "installing": "切换版本或恢复服务"}[Read(home).State]
	if phase == "" {
		return Busy()
	}
	return releaseinfo.Problem("update_busy", "正在"+phase+"，请等本次更新结束后重试。")
}
func Busy() error {
	return releaseinfo.Problem("update_busy", "正在检查或安装更新，请稍后再试。")
}
func updateInterrupted() error {
	return releaseinfo.Problem("update_interrupted", "上次升级中断，已恢复原版本。")
}

func (cfg Options) begin(operation string) (Record, func(), error) {
	var s Record
	if err := service.EnsureHome(cfg.Home); err != nil {
		return s, nil, err
	}
	unlock, err := service.Lock(cfg.Home, updateLock)
	if err != nil {
		return s, nil, busyAt(cfg.Home)
	}
	s = Read(cfg.Home)
	s.CurrentVersion = releaseinfo.BuildVersion
	s.Mode = cfg.Updates.Mode
	s.Managed, _ = service.UserManager(cfg.Home).Owned()
	if _, err := os.Stat(journalPath(cfg.Home)); !os.IsNotExist(err) {
		unlock()
		return s, nil, Busy()
	}
	if s.OperationID != operation {
		if operation != "" || time.Since(s.Handoff) < 20*time.Second {
			unlock()
			return s, nil, Busy()
		}
		s.finish(updateInterrupted())
	}

	return s, unlock, nil
}

func (cfg Options) lookup(ctx context.Context, s *Record, base, version string) error {
	now := time.Now().UTC()
	s.LastCheckedAt = &now
	s.State = "checking"
	s.Progress = 0
	s.Error = nil
	s.LatestVersion = ""
	s.ReleaseNotesURL = ""
	s.Source = ""
	s.Pinned = version != ""
	s.Release = Manifest{}
	if err := s.Save(cfg.Home); err != nil {
		return err
	}
	m, err := cfg.readRelease(ctx, base, version)
	// An older public release is not an installation request. Keep explicit
	// version checks and every installation subject to downgrade protection.
	if err != nil && version == "" && failure(err).Code == "update_downgrade" && validVersion(s.CurrentVersion) && semver.Compare("v"+m.Version, "v"+s.CurrentVersion) < 0 {
		s.State = "idle"
		return s.Save(cfg.Home)
	}
	if err != nil {
		s.Error = failure(err)
		s.State = "failed"
		_ = s.Save(cfg.Home)
		return s.Error
	}
	s.Release = m
	s.LatestVersion = m.Version
	s.ReleaseNotesURL = m.ReleaseNotesURL
	s.Source = base
	s.State = "idle"
	if validVersion(releaseinfo.BuildVersion) && semver.Compare("v"+m.Version, "v"+releaseinfo.BuildVersion) > 0 || !validVersion(releaseinfo.BuildVersion) && version != "" {
		s.State = "available"
	}
	return s.Save(cfg.Home)
}
func (s *Record) availableFrom(base string) bool {
	return s.State == "available" && !s.Pinned && s.Source == base
}
func (s *Record) prepare(home string, chat, auto bool) error {
	if s.State != "available" {
		return releaseinfo.Problem("update_unavailable", "没有可安装的新版本。")
	}
	s.State = "downloading"
	s.Progress = 0
	s.OperationID = record.NewID()
	s.Chat = chat
	s.Automatic = auto
	s.Handoff = time.Now().UTC()
	s.LastResult = nil
	return s.Save(home)
}

func (cfg Options) Command(ctx context.Context, o control.UpdateOptions) (updates.UpdateStatus, error) {
	cfg.progress = o.Progress
	cfg.report("正在检查更新…")
	limit := time.Duration(0)
	if o.Operation != "" {
		// The submitting service has to finish publishing the handoff first.
		limit = 15 * time.Second
	} else if Read(cfg.Home).State == "checking" {
		// A freshly started service checks on its own, for at most 35 seconds.
		limit = 40 * time.Second
	}
	if limit > 0 {
		wait, cancel := context.WithTimeout(ctx, limit)
		unlock, err := service.WaitLock(wait, cfg.Home, updateLock)
		cancel()
		if o.Operation == "" && errors.Is(err, context.DeadlineExceeded) {
			return updates.UpdateStatus{}, Busy()
		}
		if err != nil {
			return updates.UpdateStatus{}, err
		}
		unlock()
	}
	s, unlock, err := cfg.begin(o.Operation)
	if err != nil {
		return s.UpdateStatus, err
	}
	defer unlock()
	if o.Operation == "" {
		err = cfg.lookup(ctx, &s, ReleaseBase(o.URL), o.Version)
		if err != nil || o.Check || s.State != "available" {
			return s.UpdateStatus, err
		}
		if err = s.prepare(cfg.Home, false, false); err != nil {
			return s.UpdateStatus, err
		}
	} else if s.State != "downloading" || time.Since(s.Handoff) > 20*time.Second || s.Release.validate(s.LatestVersion) != nil {
		return s.UpdateStatus, Busy()
	}
	s.Handoff = time.Time{}
	err = cfg.applyUpdate(ctx, &s, o.NoStart)
	if errors.Is(err, syscall.ENOSPC) {
		err = releaseinfo.Problem("update_no_space", "磁盘空间不足，已取消升级。")
	}
	if err != nil && s.OperationID != "" {
		s.finish(err)
		_ = s.Save(cfg.Home)
	}
	return s.UpdateStatus, err
}

type Options struct {
	config.Config
	Route      *outbound.Route
	CheckToken func() error
	progress   func(string)
}

type Control struct {
	Current atomic.Pointer[Service]
	Staging atomic.Bool
}
type Service struct {
	Config   Options
	ReadMode func() string
	SaveMode func(context.Context, string) error
	Store    *sqlite.Store
	pending  sync.Map
	Launch   func(context.Context, string) error
}

func (u *Service) mode() string {
	if u.ReadMode != nil {
		return u.ReadMode()
	}
	return u.Config.Updates.Mode
}
func (u *Service) Status() updates.UpdateStatus {
	s := Read(u.Config.Home)
	s.Mode = u.mode()
	s.CurrentVersion = releaseinfo.BuildVersion
	s.Managed = os.Getenv("SPROUT_MANAGED") == "1"
	return s.UpdateStatus
}
func (u *Service) SetMode(ctx context.Context, mode string) (updates.UpdateStatus, error) {
	if mode != "off" && mode != "auto" && mode != "notify" {
		return u.Status(), releaseinfo.Problem("invalid_params", "请选择 off、notify 或 auto。")
	}
	err := u.SaveMode(ctx, mode)
	if err != nil {
		return u.Status(), releaseinfo.Problem("revision_conflict", "未能保存更新设置，请刷新后重试。")
	}
	return u.Status(), nil
}
func (u *Service) Check(ctx context.Context) (updates.UpdateStatus, error) {
	s, unlock, err := u.Config.begin("")
	if err != nil {
		return u.Status(), err
	}
	defer unlock()
	err = u.Config.lookup(ctx, &s, ReleaseBase(""), "")
	return u.Status(), err
}
func (u *Service) Apply(ctx context.Context) (updates.UpdateStatus, error) {
	return u.submit(ctx, nil, false)
}
func (u *Service) submit(ctx context.Context, i *a.Invocation, auto bool) (updates.UpdateStatus, error) {
	cfg := u.Config
	s, unlock, err := cfg.begin("")
	if err != nil {
		return u.Status(), err
	}
	defer unlock()
	base := ReleaseBase("")
	if !s.availableFrom(base) || s.Release.validate(s.LatestVersion) != nil || s.LastCheckedAt == nil || time.Since(*s.LastCheckedAt) >= 24*time.Hour {
		if auto {
			return u.Status(), Busy()
		}
		if err = cfg.lookup(ctx, &s, base, ""); err != nil {
			return u.Status(), err
		}
	}
	if !validVersion(releaseinfo.BuildVersion) {
		return u.Status(), releaseinfo.Problem("update_unavailable", "开发版本不参与自动比较。")
	}
	if err = s.prepare(cfg.Home, i != nil, auto); err != nil {
		return u.Status(), err
	}
	id := s.OperationID
	if i != nil {
		u.pending.Store(id, *i)
	}
	err = u.Launch(ctx, id)
	if err != nil {
		u.pending.Delete(id)
		s.finish(err)
		_ = s.Save(cfg.Home)
		return u.Status(), s.Error
	}
	return u.Status(), nil
}

func (cfg Options) LaunchUpdate(ctx context.Context, id string) error {
	binary, err := os.Executable()
	if err == nil {
		args := []string{"--home", cfg.Home, "--config", cfg.ConfigPath, "update", "--operation", id}
		if os.Getenv("SPROUT_MANAGED") == "1" {
			err = service.UserManager(cfg.Home).Detach(ctx, binary, args...)
		} else {
			cmd := exec.Command(binary, args...)
			cmd.Dir = cfg.Home
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if err = cmd.Start(); err == nil {
				go cmd.Wait()
			}
		}
	}
	return err
}

func (u *Service) Periodic() job.Check {
	return job.Check{Name: "updates", Interval: time.Minute, Timeout: 35 * time.Second, Run: func(ctx context.Context, now time.Time) error {
		u.reap()
		mode := u.mode()
		if mode == "off" || !validVersion(releaseinfo.BuildVersion) || ReleaseBase("") == "" {
			return nil
		}
		s := Read(u.Config.Home)
		if s.LastCheckedAt == nil || now.Sub(*s.LastCheckedAt) >= 24*time.Hour {
			if _, err := u.Check(ctx); err != nil {
				return err
			}
			s = Read(u.Config.Home)
		}
		if u.mode() == "auto" && s.availableFrom(ReleaseBase("")) {
			if idle, err := u.Store.ReserveIdle(ctx, false); err == nil && idle {
				_, err = u.submit(ctx, nil, true)
				return err
			}
		}
		return nil
	}}
}

// A dead helper must not leave the process-local claim gate closed.
func (u *Service) reap() {
	home := u.Config.Home
	unlock, err := service.Lock(home, updateLock)
	if err != nil {
		return
	}
	defer unlock()
	s := Read(home)
	if _, e := os.Stat(journalPath(home)); !os.IsNotExist(e) {
		return
	}
	if s.OperationID != "" && time.Since(s.Handoff) > 20*time.Second {
		s.finish(updateInterrupted())
		_ = s.Save(home)
	} else if s.State == "checking" {
		s.State = "failed"
		s.Error = releaseinfo.Problem("update_interrupted", "检查更新已中断。")
		_ = s.Save(home)
	}
}
func (c *Control) Reserve(w http.ResponseWriter, r *http.Request) {
	u := c.Current.Load()
	if u == nil {
		http.Error(w, "unavailable", 503)
		return
	}
	id := r.URL.Query().Get("id")
	s := Read(u.Config.Home)
	if id == "" || s.OperationID != id || s.State != "waiting" || s.Automatic && u.mode() != "auto" {
		http.Error(w, "conflict", 409)
		return
	}
	var ready bool
	var err error
	if s.Chat {
		value, ok := u.pending.Load(id)
		if !ok {
			http.Error(w, "conflict", 409)
			return
		}
		i := value.(a.Invocation)
		ready, err = u.Store.ArmRestart(r.Context(), i.Work, service.ProcessBoot, i.EffectID(), i.Authorization.Approval.ID, i.Call.Name, id)
	} else {
		ready, err = u.Store.ReserveIdle(r.Context(), true)
	}
	if err != nil {
		http.Error(w, "conflict", 409)
		return
	}
	if ready {
		go func() {
			// Reopen admission if the coordinator dies before stopping this process.
			for u.Store.Restarting.Load() {
				time.Sleep(500 * time.Millisecond)
				if Read(u.Config.Home).OperationID != id {
					u.Store.Restarting.Store(false)
					return
				}
				u.reap()
			}
		}()
	}
	_ = json.NewEncoder(w).Encode(ready)
}
