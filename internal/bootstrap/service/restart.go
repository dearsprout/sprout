package service

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	a "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
)

var ProcessBoot = record.NewID()

type Restarter struct {
	Store  *sqlite.Store
	Boot   string
	Launch func() (<-chan error, error)
}

func RestartCommand(home, config string) func() (<-chan error, error) {
	return func() (<-chan error, error) {
		binary, err := os.Executable()
		if err != nil {
			return nil, err
		}
		args := []string{"--home", home, "--config", config, "restart"}
		if os.Getenv("SPROUT_MANAGED") == "1" {
			return nil, UserManager(home).Detach(context.Background(), binary, args...)
		}
		cmd := exec.Command(binary, args...)
		cmd.Dir = home
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		return done, nil
	}
}

func (s Restarter) Restart(ctx context.Context, i a.Invocation) error {
	if !i.MainText() || i.Authorization.Approval == nil {
		return tool.InputError("重启需要在主聊界面确认。")
	}
	wait, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		ready, err := s.Store.ArmRestart(wait, i.Work, s.Boot, i.EffectID(), i.Authorization.Approval.ID, i.Call.Name, "")
		if err != nil {
			return tool.InputError("本轮无法再发起重启。")
		}
		if ready {
			break
		}
		select {
		case <-wait.Done():
			return tool.InputError("仍有任务、通话或浏览器窗口在使用，已取消重启。")
		case <-tick.C:
		}
	}
	// The CLI waits for this process to release its daemon lock. A successful
	// handoff cancels our context and leaves the in-flight call for the new host.
	done, err := s.Launch()
	if err == nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
	}
	if err := s.Store.CancelRestart(ctx, i.ID, s.Boot); err != nil {
		return err
	}
	return tool.InputError("未能启动重启流程。")
}
func (s Restarter) RecoverRestart(ctx context.Context, i a.Invocation) (string, bool, error) {
	ok, op, err := s.Store.Restarted(ctx, i.ID, s.Boot, i.EffectID())
	if err != nil || !ok || op != "" {
		return "", false, err
	}
	return `{"restarted":true,"message":"服务已重新启动，本轮已恢复。"}`, true, nil
}

func (s Restarter) RecoverUpdate(ctx context.Context, i a.Invocation) (string, bool, error) {
	ok, id, err := s.Store.Restarted(ctx, i.ID, s.Boot, i.EffectID())
	if err != nil || !ok || id == "" {
		return "", false, err
	}
	raw, err := s.Store.UpdateResult(ctx, i.ID)
	return raw, raw != "", err
}
