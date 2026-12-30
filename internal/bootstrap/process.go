package bootstrap

import (
	"context"
	"path/filepath"
	"time"

	hostexec "github.com/dearsprout/sprout/internal/adapters/exec/host"
	"github.com/dearsprout/sprout/internal/bootstrap/settings"
	processrun "github.com/dearsprout/sprout/internal/features/process"
)

// The host belongs to one service generation, including the reset boundary.
// Its private records share the file service's reset scope, never its mount.
func openProcessHost(ctx context.Context, store processrun.Store, cfg settings.Options, userHome string) (*processrun.Coordinator, *hostexec.Manager, func(), error) {
	return startProcessHost(ctx, store, hostexec.Config{
		InstanceID: cfg.InstanceID, Instance: cfg.Home, CacheDir: cfg.CacheDir(),
		UserHome: userHome, AssistantHome: cfg.AssistantHome(), StateDir: filepath.Join(cfg.Home, "work", "process"),
		Bwrap: "/usr/bin/bwrap", MaxRunning: 2, MaxDuration: 120 * time.Second,
	})
}

func startProcessHost(ctx context.Context, store processrun.Store, cfg hostexec.Config) (*processrun.Coordinator, *hostexec.Manager, func(), error) {
	host, err := hostexec.Open(ctx, cfg)
	if err != nil {
		return nil, nil, nil, err
	}
	processes, err := processrun.Open(ctx, host, store)
	if err != nil {
		_ = host.Close()
		return nil, nil, nil, err
	}
	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = processes.RunDelivery(run)
	}()
	return processes, host, func() {
		stop()
		<-done
		_ = host.Close()
	}, nil
}
